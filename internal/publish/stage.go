// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/chunk"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/magnet"
)

// DataDir is the publisher's seeding directory: every file it serves lives here
// under the exact name its torrent describes, which is what lets one seeder serve
// a chunk set and a snapshot from a single data directory.
//
// Chunk names are content addresses, so re-publishing a fork that shares objects
// with its upstream writes nothing for the shared chunks and derives the identical
// info-hashes for them: that reuse is the point of the layout, and it is why the
// directory is not per-sequence.
func DataDir(stateDir string) string { return filepath.Join(stateDir, "data") }

// stagedPublication is what staging a publication produced.
type stagedPublication struct {
	// Chunks are the staged chunk artifacts, in plan order.
	Chunks []artifact.Descriptor
	// Snapshot is the staged snapshot-document artifact whose info-hash is the
	// magnet locator (plan.md §3.2c).
	Snapshot artifact.Descriptor
	// Reused counts the chunks that were already staged, so a publisher can
	// report how much of a publication was deduplicated.
	Reused int
}

// stageChunks plans, builds, verifies and stages the publication's chunks. It runs
// before the snapshot is signed: nothing may be signed that does not already
// reconstruct the ref state being published.
func stageChunks(ctx context.Context, runner gitops.Ops, repo gitops.Repo, refSet *gitops.RefSet,
	stateDir string, sequence int64, chunkBytes int64,
) (*stagedPublication, error) {
	dataDir := DataDir(stateDir)
	scratch := filepath.Join(stateDir, "scratch", strconv.FormatInt(sequence, 10))
	defer func() { _ = os.RemoveAll(scratch) }()

	packs, err := chunk.PlanRepository(ctx, runner, repo, refSet.Refs, scratch,
		chunk.Options{TargetBytes: chunkBytes})
	if err != nil {
		return nil, err
	}
	if err := chunk.Verify(ctx, runner, scratch, packs, refSet.Head, refSet.Refs); err != nil {
		return nil, err
	}
	staged := &stagedPublication{Chunks: make([]artifact.Descriptor, 0, len(packs))}
	for _, pack := range packs {
		desc, reused, err := stageChunk(dataDir, pack)
		if err != nil {
			return nil, err
		}
		if reused {
			staged.Reused++
		}
		staged.Chunks = append(staged.Chunks, desc)
	}
	return staged, nil
}

// stageChunk puts one chunk into the data directory unless it is already there.
// The name is the content address, so an existing file with its metainfo is the
// same artifact this build would have written.
func stageChunk(dataDir string, pack chunk.Pack) (artifact.Descriptor, bool, error) {
	target := filepath.Join(dataDir, pack.Name)
	if desc, ok := loadStagedChunk(target, pack); ok {
		return desc, true, nil
	}
	dir, err := artifact.NewDir(dataDir)
	if err != nil {
		return artifact.Descriptor{}, false, err
	}
	desc, err := dir.Ingest(pack.Path, pack.Name)
	if err != nil {
		return artifact.Descriptor{}, false, err
	}
	if desc.SHA256 != pack.SHA256 {
		return artifact.Descriptor{}, false, fmt.Errorf("staged chunk %s hashes to %s, Git produced %s",
			pack.Name, desc.SHA256, pack.SHA256)
	}
	if err := writeMetainfo(desc); err != nil {
		return artifact.Descriptor{}, false, err
	}
	return desc, false, nil
}

// loadStagedChunk rebuilds a descriptor for an already staged chunk, reusing its
// stored metainfo so a re-publication produces byte-identical torrents.
func loadStagedChunk(target string, pack chunk.Pack) (artifact.Descriptor, bool) {
	if _, err := os.Stat(target); err != nil {
		return artifact.Descriptor{}, false
	}
	miBytes, err := os.ReadFile(target + ".torrent")
	if err != nil {
		return artifact.Descriptor{}, false
	}
	info, err := artifact.Parse(miBytes)
	if err != nil || info.InfoHash == "" || info.Length != pack.Size {
		return artifact.Descriptor{}, false
	}
	digest, size, err := fsx.HashFile(target)
	if err != nil || digest != pack.SHA256 || size != pack.Size {
		return artifact.Descriptor{}, false
	}
	return artifact.Descriptor{
		Name:     pack.Name,
		Path:     target,
		SHA256:   digest,
		Size:     size,
		InfoHash: info.InfoHash,
		Metainfo: miBytes,
	}, true
}

// writeMetainfo stores a descriptor's torrent next to its data, so a restarted
// publisher re-seeds without re-deriving anything.
func writeMetainfo(desc artifact.Descriptor) error {
	if err := fsx.WriteFileAtomic(desc.Path+".torrent", desc.Metainfo, 0o600); err != nil {
		return fmt.Errorf("write metainfo for %s: %w", desc.Name, err)
	}
	return nil
}

// stageSnapshot doc publishes the signed snapshot document as its own single-file
// torrent, whose info-hash is the magnet's locator.
func stageSnapshotDoc(stateDir, repository string, sequence int64, snapshotBytes []byte) (artifact.Descriptor, error) {
	name := magnet.SnapshotName(repository, sequence)
	dir, err := artifact.NewDir(DataDir(stateDir))
	if err != nil {
		return artifact.Descriptor{}, err
	}
	src := filepath.Join(stateDir, "snapshots", strconv.FormatInt(sequence, 10)+".json")
	if err := fsx.WriteFileAtomic(src, snapshotBytes, 0o600); err != nil {
		return artifact.Descriptor{}, fmt.Errorf("write snapshot: %w", err)
	}
	desc, err := dir.Ingest(src, name)
	if err != nil {
		return artifact.Descriptor{}, err
	}
	return desc, writeMetainfo(desc)
}

// dataRel is the state-relative path of a file inside the seeding directory.
func dataRel(name string) string { return filepath.Join("data", name) }
