// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package publish implements the publisher half of the got protocol: split the
// published refs into content-addressed Git pack chunks, verify they reconstruct
// that ref state, describe each chunk as an immutable torrent artifact, sign the
// snapshot that names them, publish the snapshot itself as a second immutable
// torrent, start seeding, and only then publish the mutable pointer.
//
// The write order is a safety property, not an implementation detail: nothing a
// consumer can reach may reference bytes that are not already staged, hashed,
// and being seeded.
//
// Chunking is the write-amplification fix. A single full bundle changes whenever
// any object changes, so every publish — and every fork — republished the whole
// repository. A chunk is addressed by its content, so a fork with extra commits
// keeps its upstream's chunks byte-identical and therefore seeds the very same
// torrents (plan.md §3.2d).
package publish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// KeyPath is the repository signing key location inside the publisher state
// directory. It is never exported: publications contain refs and objects only.
const KeyPath = "keys/repository.ed25519"

// ErrNotInitialised reports a repository without a signing key.
var ErrNotInitialised = errors.New("repository is not initialised for publishing")

// Options configures one publication run.
type Options struct {
	// RepoPath is any path inside the repository to publish (default ".").
	RepoPath string
	// PointerPath is where the mutable pointer is written. Empty means
	// <git-dir>/got/pointer.json, which is also the default consumers use.
	PointerPath string
	// ListenAddr is the torrent listen address (default every interface, random port);
	// an explicit non-wildcard host is what the publication announces verbatim.
	ListenAddr string
	// TorrentPath, when set, is where a copy of the publication is written as a
	// `.torrent` file: the snapshot torrent with the publisher's addresses added, so
	// the publication can be handed over as a document instead of a link.
	TorrentPath string
	// ChunkBytes is the chunk size to aim for. Zero means the default, which is chosen so
	// that an update costs about one chunk rather than the whole repository.
	ChunkBytes int64
	// Limits bounds what the seeder may consume. Zero fields mean unlimited, which is
	// the right answer for a laptop; a service sets them once.
	Limits torrentx.Limits
	// Now supplies the publication timestamp; tests pin it.
	Now func() time.Time
}

// Result reports what one publication produced. The caller owns Seeder and
// must close it when it stops serving.
type Result struct {
	Repository       string
	Sequence         int64
	Snapshot         *snapshot.Snapshot
	SnapshotPath     string
	SnapshotBytes    []byte
	Digest           string
	Chunks           []artifact.Descriptor
	ReusedChunks     int
	SnapshotArtifact artifact.Descriptor
	Magnet           string
	Packed           string
	TorrentPath      string
	PointerPath      string
	Seeder           *torrentx.Seeder
}

// NewChunkCount reports how many chunks this publication added rather than reused.
func (r *Result) NewChunkCount() int { return len(r.Chunks) - r.ReusedChunks }

// Resume re-seeds the most recent publication without creating a new sequence.
// It refreshes the pointer's peer list, which is how a publisher that restarted
// keeps serving the same immutable artifacts and the same magnet link.
func Resume(ctx context.Context, opts Options) (*Result, error) {
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := runner.Open(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	key, err := LoadKey(repo.GitDir())
	if err != nil {
		return nil, err
	}
	stateDir := state.PublisherDir(repo.GitDir())
	previous, err := loadPrevious(repo.GitDir(), stateDir, key)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.SeedWithLimits(ctx, DataDir(stateDir), opts.ListenAddr, opts.Limits, metainfos(previous)...)
	if err != nil {
		return nil, err
	}
	if err := republish(ctx, opts, key, stateDir, previous, seeder); err != nil {
		seeder.Close()
		return nil, err
	}
	return resumeResult(previous, seeder, opts, stateDir, key)
}

// metainfos collects every torrent a stored publication serves: its chunks, then
// its snapshot document.
func metainfos(previous *previousPublication) [][]byte {
	all := make([][]byte, 0, len(previous.chunks)+1)
	for _, desc := range previous.chunks {
		all = append(all, desc.Metainfo)
	}
	return append(all, previous.snapshot.Metainfo)
}

// republish rewrites the pointer for an already staged publication.
func republish(ctx context.Context, opts Options, key *identity.Key, stateDir string,
	previous *previousPublication, seeder *torrentx.Seeder,
) error {
	_ = ctx
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		return err
	}
	record := previous.record
	return writePointer(pointerFile, stateDir, key, record.Sequence, record.SnapshotDigest,
		previous.chunks, seeder.Addrs())
}

// resumeResult reports a re-seeded publication.
func resumeResult(previous *previousPublication, seeder *torrentx.Seeder, opts Options,
	stateDir string, key *identity.Key,
) (*Result, error) {
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		return nil, err
	}
	link, err := magnetLink(previous.snapshot, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	short, err := packedLink(key, previous.record.Sequence, previous.snapshot, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	torrentFile, err := writeTorrent(opts.TorrentPath, previous.snapshot, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	record := previous.record
	return &Result{
		Repository:       key.ID(),
		Sequence:         record.Sequence,
		Snapshot:         previous.snapshotDoc,
		SnapshotPath:     filepath.Join(stateDir, record.Snapshot),
		SnapshotBytes:    previous.snapshotBytes,
		Digest:           record.SnapshotDigest,
		Chunks:           previous.chunks,
		ReusedChunks:     len(previous.chunks),
		SnapshotArtifact: previous.snapshot,
		Magnet:           link,
		Packed:           short,
		TorrentPath:      torrentFile,
		PointerPath:      pointerFile,
		Seeder:           seeder,
	}, nil
}

// Init creates a repository signing key if one does not exist yet and returns
// the repository ID. It refuses to overwrite an existing key.
func Init(gitDir string) (string, error) {
	dir := state.PublisherDir(gitDir)
	path := filepath.Join(dir, KeyPath)
	if _, err := os.Stat(path); err == nil {
		key, err := identity.LoadFile(path)
		if err != nil {
			return "", err
		}
		return key.ID(), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat repository key %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create key directory: %w", err)
	}
	key, err := identity.Generate()
	if err != nil {
		return "", err
	}
	if err := key.WriteFile(path); err != nil {
		return "", err
	}
	return key.ID(), nil
}

// LoadKey reads the repository signing key from a git directory.
func LoadKey(gitDir string) (*identity.Key, error) {
	path := filepath.Join(state.PublisherDir(gitDir), KeyPath)
	key, err := identity.LoadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no signing key at %s", ErrNotInitialised, path)
	}
	return key, err
}

// Publish runs the full publication pipeline and returns the running seeder.
func Publish(ctx context.Context, opts Options) (*Result, error) {
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := runner.Open(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	key, err := LoadKey(repo.GitDir())
	if err != nil {
		return nil, err
	}
	refSet, err := repo.PublicRefs(ctx)
	if err != nil {
		return nil, err
	}
	stateDir := state.PublisherDir(repo.GitDir())
	prev, err := loadPublisherState(stateDir, key)
	if err != nil {
		return nil, err
	}
	sequence := int64(1)
	if prev != nil {
		sequence = prev.Sequence + 1
	}
	staged, err := stageChunks(ctx, runner, repo, refSet, stateDir, sequence, opts.ChunkBytes)
	if err != nil {
		return nil, err
	}
	return publishSnapshot(ctx, opts, key, refSet, stateDir, prev, sequence, staged)
}

// publishSnapshot signs the snapshot, stages it as its own torrent, seeds every
// chunk plus the snapshot, and only then writes state and the pointer.
func publishSnapshot(ctx context.Context, opts Options, key *identity.Key, refSet *gitops.RefSet,
	stateDir string, prev *state.Publisher, sequence int64, staged *stagedPublication,
) (*Result, error) {
	snap, err := buildSnapshot(opts, key, refSet, prev, sequence, staged.Chunks)
	if err != nil {
		return nil, err
	}
	digest, err := snap.Digest()
	if err != nil {
		return nil, err
	}
	snapshotBytes, err := snap.Encode()
	if err != nil {
		return nil, err
	}
	snapDesc, err := stageSnapshotDoc(stateDir, key.ID(), sequence, snapshotBytes)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.SeedWithLimits(ctx, DataDir(stateDir), opts.ListenAddr, opts.Limits,
		chunkMetainfos(staged.Chunks, snapDesc)...)
	if err != nil {
		return nil, err
	}
	result, err := recordPublication(opts, key, snap, digest, stateDir, staged.Chunks, snapDesc, seeder)
	if err != nil {
		seeder.Close()
		return nil, err
	}
	result.SnapshotBytes = snapshotBytes
	result.ReusedChunks = staged.Reused
	return result, nil
}

// chunkMetainfos collects the torrents one publication seeds.
func chunkMetainfos(chunks []artifact.Descriptor, snapDesc artifact.Descriptor) [][]byte {
	all := make([][]byte, 0, len(chunks)+1)
	for _, desc := range chunks {
		all = append(all, desc.Metainfo)
	}
	return append(all, snapDesc.Metainfo)
}

// recordPublication persists the publication and advertises it.
func recordPublication(opts Options, key *identity.Key, snap *snapshot.Snapshot, digest, stateDir string,
	chunks []artifact.Descriptor, snapDesc artifact.Descriptor, seeder *torrentx.Seeder,
) (*Result, error) {
	if err := savePublisherState(stateDir, key, snap, digest, chunks, snapDesc); err != nil {
		return nil, err
	}
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		return nil, err
	}
	if err := writePointer(pointerFile, stateDir, key, snap.Sequence, digest, chunks, seeder.Addrs()); err != nil {
		return nil, err
	}
	link, err := magnetLink(snapDesc, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	short, err := packedLink(key, snap.Sequence, snapDesc, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	torrentFile, err := writeTorrent(opts.TorrentPath, snapDesc, seeder.Addrs())
	if err != nil {
		return nil, err
	}
	return &Result{
		Repository:       key.ID(),
		Sequence:         snap.Sequence,
		Snapshot:         snap,
		SnapshotPath:     filepath.Join(stateDir, snapshotRel(snap.Sequence)),
		Digest:           digest,
		Chunks:           chunks,
		SnapshotArtifact: snapDesc,
		Magnet:           link,
		Packed:           short,
		TorrentPath:      torrentFile,
		PointerPath:      pointerFile,
		Seeder:           seeder,
	}, nil
}

// loadPublisherState reads the previous publisher record and checks that it
// belongs to this repository's key.
func loadPublisherState(stateDir string, key *identity.Key) (*state.Publisher, error) {
	prev, err := state.LoadPublisher(stateDir)
	if err != nil {
		return nil, err
	}
	if prev != nil && prev.Repository != key.ID() {
		return nil, fmt.Errorf("publisher state in %s belongs to repository %s, but the signing key is %s",
			stateDir, prev.Repository, key.ID())
	}
	return prev, nil
}
