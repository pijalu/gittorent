// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pijalu/gittorent/internal/chunk"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/fsx"
)

// Removal is one path a prune deleted, or would delete with DryRun.
type Removal struct {
	Path  string
	Bytes int64
	// Reason says why it went, in the words of the report.
	Reason string
}

// PruneResult reports what a prune did.
type PruneResult struct {
	Removals []Removal
	Bytes    int64
	// Kept lists, per repository, the sequences still on disk.
	Kept map[string][]int64
}

// Prune deletes what no retained snapshot references.
//
// Per repository it keeps the newest keep snapshots, every snapshot at or above the state
// record's sequence, and drops the rest; then it drops every
// chunk pack that no retained snapshot references. Three things are never touched, because
// losing them would cost the user something real: the state record (the rollback guard),
// the mirror of the newest verified snapshot (offline work), and the torrent database (the
// metainfo of packs that remain).
//
// With dryRun it reports what it would remove and changes nothing.
func Prune(root string, keep int, dryRun bool) (PruneResult, error) {
	if keep < 1 {
		return PruneResult{}, ErrKeep
	}
	info, err := Describe(root)
	if err != nil {
		return PruneResult{}, err
	}
	// Prune is the one cache-wide destructive pass, so it takes the cache root's
	// exclusive lock: fetch and the serving commands hold a shared one for as long
	// as they use the cache, and the request blocks until the last holder is done.
	// Without this a prune could delete a pack a concurrent fetch is about to hand
	// to index-pack, or a file a serving peer has open (which Windows refuses
	// outright).
	release, err := fetch.LockCache(root, true)
	if err != nil {
		return PruneResult{}, err
	}
	defer release()
	// Describe again under the lock: the first pass only validated the cache
	// before any holders were excluded, so what it saw may already be stale.
	info, err = Describe(root)
	if err != nil {
		return PruneResult{}, err
	}
	result := PruneResult{Kept: make(map[string][]int64, len(info.Repositories))}
	referenced := make(map[string]struct{})
	for _, repo := range info.Repositories {
		if err := pruneRepository(repo, keep, dryRun, &result, referenced); err != nil {
			return result, err
		}
	}
	if err := pruneChunks(root, referenced, dryRun, &result); err != nil {
		return result, err
	}
	for _, removal := range result.Removals {
		result.Bytes += removal.Bytes
	}
	return result, nil
}

// pruneRepository keeps the newest snapshots of one repository, drops the rest, and records
// which chunk digests survive. The digests a retained snapshot names are collected into
// referenced, so the shared pack store is only trimmed of what nothing needs any more.
func pruneRepository(repo Repository, keep int, dryRun bool, result *PruneResult,
	referenced map[string]struct{}) error {
	remove, retained := splitSnapshots(repo.Snapshots, keep, repo.Highest)
	for _, file := range retained {
		result.Kept[repo.ID] = append(result.Kept[repo.ID], file.Sequence)
		for _, digest := range file.Chunks {
			referenced[digest] = struct{}{}
		}
	}
	for _, file := range remove {
		// Measure before deleting: afterwards the size is gone with the file.
		size := fileSize(file.Path)
		kept, err := removeFile(file.Path, dryRun)
		if err != nil {
			return err
		}
		if kept {
			continue
		}
		result.Removals = append(result.Removals, Removal{
			Path:   file.Path,
			Bytes:  size,
			Reason: fmt.Sprintf("%s sequence %d: superseded, keep %d", repo.ID, file.Sequence, keep),
		})
	}
	return nil
}

// splitSnapshots divides a repository's snapshots into those to drop and those to keep. The
// newest keep survive, and so does every snapshot at or above guard, the sequence of the
// state record: a snapshot on disk that outranks the guard would mean the two disagree, and
// pruning is not the place to resolve that. A repository with no state record keeps
// everything, for the same reason.
func splitSnapshots(files []SnapshotFile, keep int, guard int64) (remove, retained []SnapshotFile) {
	below := 0
	for below < len(files) && files[below].Sequence < guard {
		below++
	}
	// Of the snapshots older than the guard, keep the newest keep.
	old := files[:below]
	if len(old) > keep {
		remove = append(remove, old[:len(old)-keep]...)
		old = old[len(old)-keep:]
	}
	retained = append(retained, old...)
	return remove, append(retained, files[below:]...)
}

// pruneChunks deletes the packs no retained snapshot references, with their torrent
// documents. Packs that are still referenced, and the torrent database, stay.
func pruneChunks(root string, referenced map[string]struct{}, dryRun bool, result *PruneResult) error {
	dir := ChunkDir(root)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read chunk store: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), chunk.NameSuffix) {
			continue
		}
		if _, used := referenced[digestOf(entry.Name())]; used {
			continue
		}
		if err := removePack(dir, entry.Name(), dryRun, result); err != nil {
			return err
		}
	}
	return nil
}

// removePack deletes one unreferenced pack and its torrent document, recording both.
func removePack(dir, name string, dryRun bool, result *PruneResult) error {
	for _, path := range []string{
		filepath.Join(dir, name),
		filepath.Join(dir, name+".torrent"),
	} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		// Measure before deleting: afterwards the size is gone with the file.
		size := fileSize(path)
		if !dryRun {
			// fsx.Remove rides out Windows sharing violations: a seed's last
			// handle closes in the background after the quiesce, and indexers
			// may briefly hold a freshly written pack.
			if err := fsx.Remove(path); err != nil {
				return fmt.Errorf("remove %s: %w", path, err)
			}
		}
		result.Removals = append(result.Removals, Removal{
			Path:   path,
			Bytes:  size,
			Reason: "chunk pack no retained snapshot references",
		})
	}
	return nil
}

// removeFile deletes one path unless this is a dry run, and reports whether it did.
func removeFile(path string, dryRun bool) (bool, error) {
	if dryRun {
		return false, nil
	}
	if err := fsx.Remove(path); err != nil {
		return false, fmt.Errorf("remove %s: %w", path, err)
	}
	return true, nil
}

// fileSize is the size of path, or 0 when it is already gone.
func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// MirrorOf returns the mirror path of a repository, which pruning never touches.
func MirrorOf(root, repository string) string { return fetch.MirrorPath(root, repository) }
