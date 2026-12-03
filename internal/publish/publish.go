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
	"sort"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// KeyPath is the got2 key-pair location inside the publisher state directory.
// LegacyKeyPath remains readable for an explicit migration and is never exported:
// publications contain refs, objects and the ML-DSA public key only.
const (
	KeyPath       = "keys/repository.mldsa87.pem"
	LegacyKeyPath = "keys/repository.ed25519"
)

var (
	// ErrNotInitialised reports a repository without a signing key.
	ErrNotInitialised = errors.New("repository is not initialised for publishing")
	// ErrMigrationRequired rejects new Ed25519-only publications until the
	// operator explicitly creates the repository's new got2 identity.
	ErrMigrationRequired = errors.New("post-quantum repository migration required")
)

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
	// Warn receives one line per degraded result: an archived publication whose
	// staged bytes are gone is skipped with a warning instead of failing the
	// re-seed. Nil warnings are dropped.
	Warn func(string)
	// Trackers are announce tiers (BEP 12) embedded in every staged torrent and
	// written into the pointer. Empty or nil means the publication names no
	// tracker and discovery stays DHT/PEX-only. Each inner slice is one tier.
	Trackers [][]string
	// NoTrackers is --no-tracker: no announce URLs are written or honored,
	// including carriers left in previously staged metainfo.
	NoTrackers bool
	// NoAnnounce is the --no-announce switch: the publication still names its
	// trackers (in metainfo, pointer and magnet), but this process announces
	// to nothing — no DHT item announces, no tracker announces.
	NoAnnounce bool
	// Now supplies the publication timestamp; tests pin it.
	Now func() time.Time
}

// Result reports what one publication produced. The caller owns Seeder and
// must close it when it stops serving.
type Result struct {
	Repository string
	Sequence   int64
	// GitDir is the repository's git directory — where got's own records
	// (key, staged publications) live. Automatic daemon registration hands
	// this path to the daemon, because a working copy's records are not at
	// the working-copy path the command was given.
	GitDir string
	// Seeded lists every sequence this process is serving, ascending, newest
	// last. Publish seeds exactly one; a resume seeds every recorded
	// publication whose staged bytes are still present.
	Seeded           []int64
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
	// RewrittenRefs lists the public refs this publication moved without a
	// fast-forward (a rebase, an amend). Empty for a normal publication.
	RewrittenRefs []string
}

// NewChunkCount reports how many chunks this publication added rather than reused.
func (r *Result) NewChunkCount() int { return len(r.Chunks) - r.ReusedChunks }

// Resume re-seeds every recorded publication without minting a new sequence —
// the newest one, plus every earlier publication the archive still holds staged
// bytes for. It refreshes the pointer's peer list, which is how a publisher that
// restarted keeps serving the same immutable artifacts and the same magnet link;
// the older publications stay answerable through the pinned links that name them.
// An archived publication whose files are gone is skipped with a warning, never a
// failure: the newest one must still come up.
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
	if err := requirePostQuantum(key); err != nil {
		return nil, err
	}
	stateDir := state.PublisherDir(repo.GitDir())
	previous, err := loadPrevious(repo.GitDir(), stateDir, key)
	if err != nil {
		return nil, err
	}
	archived, err := loadArchivedPublications(stateDir, key, opts.Warn)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.SeedWithLimits(ctx, DataDir(stateDir), opts.ListenAddr, opts.Limits, opts.Trackers, opts.NoTrackers, opts.NoAnnounce,
		seedMetainfos(archived, previous)...)
	if err != nil {
		return nil, err
	}
	if err := republish(ctx, opts, key, stateDir, previous, seeder); err != nil {
		seeder.Close()
		return nil, err
	}
	return resumeResult(previous, archived, seeder, opts, stateDir, key, repo.GitDir())
}

// loadArchivedPublications validates every archived record against the staged
// bytes and the signing key. Anything that cannot be re-seeded is reported
// through warn (when set) and dropped; the function fails only when the
// archive itself cannot be read.
func loadArchivedPublications(stateDir string, key *identity.Key, warn func(string)) ([]*previousPublication, error) {
	records, warnings, err := state.LoadArchivedPublishers(stateDir)
	if err != nil {
		return nil, err
	}
	for _, line := range warnings {
		warnf(warn, "%s", line)
	}
	var loaded []*previousPublication
	for _, record := range records {
		pub, err := archivedPublication(stateDir, record, key)
		if err != nil {
			warnf(warn, "not re-seeding archived publication %d: %v", record.Sequence, err)
			continue
		}
		loaded = append(loaded, pub)
	}
	return loaded, nil
}

// archivedPublication cross-checks one archived record the way loadPrevious
// checks the newest one: the key must own it and every recorded chunk and the
// snapshot torrent must still describe bytes on disk.
func archivedPublication(stateDir string, record *state.Publisher, key *identity.Key) (*previousPublication, error) {
	if record.Repository != key.ID() {
		return nil, fmt.Errorf("belongs to %s, but the signing key is %s", record.Repository, key.ID())
	}
	chunks, err := loadChunkDescriptors(stateDir, record)
	if err != nil {
		return nil, err
	}
	for _, desc := range chunks {
		if _, err := os.Stat(desc.Path); err != nil {
			return nil, fmt.Errorf("chunk %s is gone from %s", desc.Name, DataDir(stateDir))
		}
	}
	snapDesc, err := loadSnapshotDescriptor(stateDir, record)
	if err != nil {
		return nil, err
	}
	return &previousPublication{record: record, chunks: chunks, snapshot: snapDesc}, nil
}

// seedMetainfos collects every torrent the publisher seeds: each archived
// publication's chunks and snapshot, then the newest one's, deduplicated by
// info-hash because chunks are content-addressed and shared between
// publications.
func seedMetainfos(archived []*previousPublication, previous *previousPublication) [][]byte {
	all := make([]*previousPublication, 0, len(archived)+1)
	all = append(all, archived...)
	all = append(all, previous)
	seen := make(map[string]bool)
	var metainfos [][]byte
	for _, pub := range all {
		for _, desc := range append(append([]artifact.Descriptor{}, pub.chunks...), pub.snapshot) {
			if seen[desc.InfoHash] {
				continue
			}
			seen[desc.InfoHash] = true
			metainfos = append(metainfos, desc.Metainfo)
		}
	}
	return metainfos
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
		previous.chunks, seeder.Addrs(), opts.Trackers)
}

// resumeResult reports a re-seeded publication. Seeded lists every sequence the
// process is serving, ascending, newest last.
func resumeResult(previous *previousPublication, archived []*previousPublication,
	seeder *torrentx.Seeder, opts Options, stateDir string, key *identity.Key, gitDir string,
) (*Result, error) {
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		return nil, err
	}
	link, err := magnetLink(previous.snapshot, seeder.Addrs(), opts.Trackers)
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
	seeded := make([]int64, 0, len(archived)+1)
	for _, pub := range archived {
		seeded = append(seeded, pub.record.Sequence)
	}
	seeded = append(seeded, record.Sequence)
	return &Result{
		Repository:       key.ID(),
		Sequence:         record.Sequence,
		GitDir:           gitDir,
		Seeded:           seeded,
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

// warnf reports one degraded result through the caller's callback, dropping
// the line when no callback is configured.
func warnf(warn func(string), format string, args ...any) {
	if warn == nil {
		return
	}
	warn(fmt.Sprintf(format, args...))
}

// Init creates a got2 key pair if no repository key exists. An existing got1
// key is returned unchanged: migrating its public identity requires Upgrade.
func Init(gitDir string) (string, error) {
	if key, err := LoadKey(gitDir); err == nil {
		return key.ID(), nil
	} else if !errors.Is(err, ErrNotInitialised) {
		return "", err
	}
	path := filepath.Join(state.PublisherDir(gitDir), KeyPath)
	key, err := identity.Generate()
	if err != nil {
		return "", err
	}
	if err := key.WriteFile(path); err != nil {
		return "", err
	}
	return key.ID(), nil
}

// Upgrade explicitly migrates a got1 key to a new got2 identity. The Ed25519
// discovery key and publication sequence continue, while a fresh ML-DSA-87 key
// becomes the sole snapshot authenticator. The legacy file is left for recovery.
func Upgrade(gitDir string) (oldID, newID string, err error) {
	key, err := LoadKey(gitDir)
	if err != nil {
		return "", "", err
	}
	oldID = key.ID()
	if key.PostQuantum() {
		return oldID, oldID, nil
	}
	upgraded, err := key.Upgrade()
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(state.PublisherDir(gitDir), KeyPath)
	if err := upgraded.WriteFile(path); err != nil {
		return "", "", err
	}
	return oldID, upgraded.ID(), nil
}

// KeyFilePath reports the active key path after a successful Init or Upgrade.
func KeyFilePath(gitDir string) string {
	dir := state.PublisherDir(gitDir)
	path := filepath.Join(dir, KeyPath)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return filepath.Join(dir, LegacyKeyPath)
}

// LoadKey reads the active got2 key pair, or the got1 key when no upgraded pair
// exists. Publication paths separately require post-quantum authentication.
func LoadKey(gitDir string) (*identity.Key, error) {
	dir := state.PublisherDir(gitDir)
	path := filepath.Join(dir, KeyPath)
	key, err := identity.LoadFile(path)
	if err == nil {
		if !key.PostQuantum() {
			return nil, fmt.Errorf("%w: got2 key file %s contains no ML-DSA-87 key", ErrMigrationRequired, path)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	legacyPath := filepath.Join(dir, LegacyKeyPath)
	key, legacyErr := identity.LoadFile(legacyPath)
	if legacyErr == nil {
		return key, nil
	}
	if errors.Is(legacyErr, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no signing key at %s or %s", ErrNotInitialised, path, legacyPath)
	}
	return nil, legacyErr
}

func requirePostQuantum(key *identity.Key) error {
	if key.PostQuantum() {
		return nil
	}
	return fmt.Errorf("%w: run `got init --post-quantum` to create a new got2 identity; the old got1 ID remains %s", ErrMigrationRequired, key.ID())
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
	if err := requirePostQuantum(key); err != nil {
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
	rewritten := rewrittenRefs(ctx, runner, repo, prev, refSet)
	staged, err := stageChunks(ctx, runner, repo, refSet, stateDir, sequence, opts.ChunkBytes, opts.Trackers)
	if err != nil {
		return nil, err
	}
	return publishSnapshot(ctx, opts, key, refSet, stateDir, prev, sequence, staged, rewritten, repo.GitDir())
}

// publishSnapshot signs the snapshot, stages it as its own torrent, seeds every
// chunk plus the snapshot, and only then writes state and the pointer.
func publishSnapshot(ctx context.Context, opts Options, key *identity.Key, refSet *gitops.RefSet,
	stateDir string, prev *state.Publisher, sequence int64, staged *stagedPublication, rewritten []string,
	gitDir string,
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
	snapDesc, err := stageSnapshotDoc(stateDir, key.ID(), sequence, snapshotBytes, opts.Trackers)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.SeedWithLimits(ctx, DataDir(stateDir), opts.ListenAddr, opts.Limits, opts.Trackers, opts.NoTrackers, opts.NoAnnounce,
		chunkMetainfos(staged.Chunks, snapDesc)...)
	if err != nil {
		return nil, err
	}
	result, err := recordPublication(opts, key, snap, digest, stateDir, staged.Chunks, snapDesc, seeder, rewritten, gitDir)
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
	chunks []artifact.Descriptor, snapDesc artifact.Descriptor, seeder *torrentx.Seeder, rewritten []string,
	gitDir string,
) (*Result, error) {
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		return nil, err
	}
	if err := savePublisherState(stateDir, key, snap, digest, chunks, snapDesc, pointerFile); err != nil {
		return nil, err
	}
	if err := writePointer(pointerFile, stateDir, key, snap.Sequence, digest, chunks, seeder.Addrs(), opts.Trackers); err != nil {
		return nil, err
	}
	link, err := magnetLink(snapDesc, seeder.Addrs(), opts.Trackers)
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
		Repository: key.ID(),
		Sequence:   snap.Sequence,
		GitDir:     gitDir,
		// Seeded lists every sequence this process is serving, ascending, newest
		// last. Publish seeds exactly one; a resume seeds every recorded
		// publication whose staged bytes are still present.
		Seeded:           []int64{snap.Sequence},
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
		RewrittenRefs:    rewritten,
	}, nil
}

// rewrittenRefs names the public refs this publication moves without a
// fast-forward: the ref existed in the previous publication and its new commit
// does not contain the old one. That is legitimate — a rebase or an amended
// branch is the publisher's decision — but it is the one move existing clients
// cannot follow by fast-forward, so the CLI surfaces it as a warning.
func rewrittenRefs(ctx context.Context, runner *gitengine.Engine, repo gitops.Repo, prev *state.Publisher, refSet *gitops.RefSet) []string {
	if prev == nil || len(prev.Refs) == 0 {
		return nil
	}
	previous := prev.Refs
	current := refSet.Refs
	names := make([]string, 0, len(current))
	for name := range current {
		names = append(names, name)
	}
	sort.Strings(names)
	var rewritten []string
	for _, name := range names {
		old, existed := previous[name]
		if !existed || old == current[name] {
			continue
		}
		descendant, err := runner.IsAncestor(ctx, repo.GitDir(), old, current[name])
		if err != nil {
			// An unreadable old commit (history gone from the object database)
			// is not evidence of a rewrite; stay quiet rather than cry wolf.
			continue
		}
		if !descendant {
			rewritten = append(rewritten, name)
		}
	}
	return rewritten
}

// loadPublisherState reads the previous publisher record and checks that it
// belongs to this repository's key.
func loadPublisherState(stateDir string, key *identity.Key) (*state.Publisher, error) {
	prev, err := state.LoadPublisher(stateDir)
	if err != nil {
		return nil, err
	}
	if prev != nil && prev.Repository != key.ID() {
		// An explicit got1 -> got2 upgrade retains the discovery key and the
		// sequence chain. Any other identity change is still a hard failure.
		legacy, legacyErr := identity.ParseLegacyRepoID(prev.Repository)
		if !key.PostQuantum() || legacyErr != nil || !legacy.Equal(key.Public()) {
			return nil, fmt.Errorf("publisher state in %s belongs to repository %s, but the signing key is %s",
				stateDir, prev.Repository, key.ID())
		}
	}
	return prev, nil
}
