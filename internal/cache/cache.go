// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package cache keeps a local cache directory from growing without bound.
//
// Nothing here decides what a consumer trusts: verification, the rollback guard and the
// mirrored history are the fetch path's business. This package only deletes what no
// retained snapshot references, and it refuses to touch the pieces that make a cache
// usable offline — the newest verified snapshot, its mirror, and the state record that
// enforces sequence monotonicity.
package cache

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pijalu/gittorent/internal/chunk"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
)

// ChunkDir is where content-addressed chunk packs live, shared by every repository in a
// cache root. It mirrors fetch's layout, which owns it.
func ChunkDir(root string) string { return fetch.ChunkDir(root) }

// RepoDir is the cache directory of one repository ID.
func RepoDir(root, repository string) string { return fetch.RepoDir(root, repository) }

var (
	// ErrNoCache reports a path that holds no got cache.
	ErrNoCache = errors.New("not a got cache directory")
	// ErrKeep reports an out-of-range retention count.
	ErrKeep = errors.New("keep count must be at least 1")
)

// SnapshotFile is one verified snapshot document kept on disk.
type SnapshotFile struct {
	Sequence int64
	Path     string
	// Chunks are the SHA-256 digests of the chunk packs this snapshot references.
	Chunks []string
}

// Repository summarises one repository's share of the cache.
type Repository struct {
	ID string
	// Highest is the highest sequence this cache verified, from the state record.
	Highest int64
	// Snapshots are the snapshot documents on disk, newest last.
	Snapshots []SnapshotFile
	// Bytes is what this repository's directory occupies.
	Bytes int64
}

// Info is a read-only summary of a cache root.
type Info struct {
	Root         string
	Repositories []Repository
	// ChunkPacks and ChunkBytes describe the shared pack store.
	ChunkPacks int
	ChunkBytes int64
}

// Describe summarises a cache root without changing anything.
func Describe(root string) (Info, error) {
	if _, err := os.Stat(root); err != nil {
		return Info{}, fmt.Errorf("%w: %s", ErrNoCache, root)
	}
	info := Info{Root: root}
	entries, err := os.ReadDir(filepath.Join(root, "repos"))
	if err != nil && !os.IsNotExist(err) {
		return Info{}, fmt.Errorf("read cache repositories: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		repo, err := describeRepository(root, entry.Name())
		if err != nil {
			return Info{}, err
		}
		info.Repositories = append(info.Repositories, repo)
	}
	sort.Slice(info.Repositories, func(i, j int) bool {
		return info.Repositories[i].ID < info.Repositories[j].ID
	})
	packs, bytes, err := scanChunks(root)
	if err != nil {
		return Info{}, err
	}
	info.ChunkPacks, info.ChunkBytes = len(packs), bytes
	return info, nil
}

// describeRepository reads one repository directory: its state record, its snapshot
// documents, and how much space it occupies.
func describeRepository(root, id string) (Repository, error) {
	dir := RepoDir(root, id)
	repo := Repository{ID: id, Bytes: directoryBytes(dir)}
	if client, err := stateHighest(dir); err == nil {
		repo.Highest = client
	}
	snapshots, err := readSnapshots(dir)
	if err != nil {
		return Repository{}, err
	}
	repo.Snapshots = snapshots
	return repo, nil
}

// stateHighest returns the highest verified sequence, or 0 when there is no record.
func stateHighest(dir string) (int64, error) {
	client, err := state.LoadClient(dir)
	if err != nil {
		return 0, err
	}
	if client == nil {
		// A repository directory without a state record is a cache that never finished its
		// first verification; there is no highest sequence to report.
		return 0, nil
	}
	return client.Sequence, nil
}

// readSnapshots loads every snapshot document in a repository cache and the chunk packs
// each one references.
func readSnapshots(dir string) ([]SnapshotFile, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "snapshots"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read snapshots of %s: %w", dir, err)
	}
	var files []SnapshotFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, "snapshots", entry.Name())
		file, err := readSnapshot(path)
		if err != nil {
			// Refuse rather than guess: if a snapshot cannot be read, this code cannot know
			// which packs it references, and deleting on a guess is how a prune loses data.
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Sequence < files[j].Sequence })
	return files, nil
}

// readSnapshot parses one snapshot document and lists the packs it references.
func readSnapshot(path string) (SnapshotFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SnapshotFile{}, err
	}
	snap, err := snapshot.Decode(data)
	if err != nil {
		return SnapshotFile{}, err
	}
	file := SnapshotFile{Sequence: snap.Sequence, Path: path}
	for _, artifact := range snap.Artifacts {
		file.Chunks = append(file.Chunks, artifact.SHA256)
	}
	return file, nil
}

// scanChunks lists the chunk packs in the shared store and their total size.
func scanChunks(root string) (map[string]int64, int64, error) {
	entries, err := os.ReadDir(ChunkDir(root))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("read chunk store: %w", err)
	}
	packs := make(map[string]int64, len(entries))
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), chunk.NameSuffix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		packs[digestOf(entry.Name())] = info.Size()
		total += info.Size()
	}
	return packs, total, nil
}

// digestOf turns a chunk file name back into the digest it is addressed by.
func digestOf(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, chunk.NamePrefix), chunk.NameSuffix)
}

// directoryBytes sums the size of every regular file below dir.
func directoryBytes(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
