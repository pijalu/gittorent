// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package publish implements the publisher half of the got protocol:
// export an explicit ref allowlist into a Git bundle, verify it, describe it as
// an immutable torrent artifact, sign the snapshot that names it, start seeding,
// and only then publish the mutable pointer.
//
// The write order is a safety property, not an implementation detail: nothing a
// consumer can reach may reference bytes that are not already staged, hashed,
// and being seeded.
package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// KeyPath is the repository signing key location inside the publisher state
// directory. It is never exported: bundles contain refs and objects only.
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
	// ListenAddr is the torrent listen address (default loopback, random port).
	ListenAddr string
	// Now supplies the publication timestamp; tests pin it.
	Now func() time.Time
}

// Result reports what one publication produced. The caller owns Seeder and
// must close it when it stops serving.
type Result struct {
	Repository    string
	Sequence      int64
	Snapshot      *snapshot.Snapshot
	SnapshotPath  string
	SnapshotBytes []byte
	Digest        string
	Descriptor    artifact.Descriptor
	PointerPath   string
	Seeder        *torrentx.Seeder
}

// Resume re-seeds the most recent publication without creating a new sequence.
// It refreshes the pointer's peer list, which is how a publisher that restarted
// keeps serving the same immutable artifacts.
func Resume(ctx context.Context, opts Options) (*Result, error) {
	runner, err := gitx.New(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := runner.Open(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	key, err := LoadKey(repo.GitDir)
	if err != nil {
		return nil, err
	}
	stateDir := state.PublisherDir(repo.GitDir)
	record, err := state.LoadPublisher(stateDir)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, fmt.Errorf("nothing published in %s yet; run `got publish` first", repo.GitDir)
	}
	if record.Repository != key.ID() {
		return nil, fmt.Errorf("published state belongs to %s, but the signing key is %s", record.Repository, key.ID())
	}
	desc, snapshotBytes, snap, err := loadPublishedArtifact(stateDir, record)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.Seed(ctx, filepath.Dir(desc.Path), opts.ListenAddr, desc.Metainfo)
	if err != nil {
		return nil, err
	}
	pointerFile, err := pointerPath(opts, stateDir)
	if err != nil {
		seeder.Close()
		return nil, err
	}
	if err := writePointer(pointerFile, stateDir, key, record.Sequence, record.SnapshotDigest,
		record.Snapshot, desc, seeder.Addrs()); err != nil {
		seeder.Close()
		return nil, err
	}
	return &Result{
		Repository:    key.ID(),
		Sequence:      record.Sequence,
		Snapshot:      snap,
		SnapshotPath:  filepath.Join(stateDir, record.Snapshot),
		SnapshotBytes: snapshotBytes,
		Digest:        record.SnapshotDigest,
		Descriptor:    desc,
		PointerPath:   pointerFile,
		Seeder:        seeder,
	}, nil
}

// loadPublishedArtifact rebuilds the artifact descriptor for a recorded
// publication from the metainfo stored next to it.
func loadPublishedArtifact(stateDir string, record *state.Publisher) (artifact.Descriptor, []byte, *snapshot.Snapshot, error) {
	if len(record.Artifacts) != 1 {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("publisher state lists %d artifacts, this build serves exactly 1",
			len(record.Artifacts))
	}
	rec := record.Artifacts[0]
	miPath := filepath.Join(stateDir, rec.Torrent)
	miBytes, err := os.ReadFile(miPath)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("read stored metainfo %s: %w", miPath, err)
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, err
	}
	if info.InfoHash != rec.InfoHash || info.Length != rec.Size {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("stored metainfo for %s does not match the publisher record", rec.InfoHash)
	}
	snapshotBytes, err := os.ReadFile(filepath.Join(stateDir, record.Snapshot))
	if err != nil {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("read stored snapshot: %w", err)
	}
	snap, err := snapshot.Decode(snapshotBytes)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, err
	}
	desc := artifact.Descriptor{
		Name:     rec.Name,
		Path:     filepath.Join(stateDir, "staging", strconv.FormatInt(record.Sequence, 10), rec.Name),
		SHA256:   rec.SHA256,
		Size:     rec.Size,
		InfoHash: rec.InfoHash,
		Metainfo: miBytes,
	}
	return desc, snapshotBytes, snap, nil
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
	runner, err := gitx.New(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := runner.Open(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	key, err := LoadKey(repo.GitDir)
	if err != nil {
		return nil, err
	}
	refSet, err := repo.PublicRefs(ctx)
	if err != nil {
		return nil, err
	}
	stateDir := state.PublisherDir(repo.GitDir)
	prev, err := loadPublisherState(stateDir, key)
	if err != nil {
		return nil, err
	}
	sequence := int64(1)
	if prev != nil {
		sequence = prev.Sequence + 1
	}
	desc, err := stageArtifact(ctx, repo, refSet, stateDir, sequence)
	if err != nil {
		return nil, err
	}
	seeder, err := torrentx.Seed(ctx, filepath.Dir(desc.Path), opts.ListenAddr, desc.Metainfo)
	if err != nil {
		return nil, err
	}
	result, err := recordPublication(ctx, opts, key, refSet, stateDir, prev, sequence, desc, seeder)
	if err != nil {
		seeder.Close()
		return nil, err
	}
	return result, nil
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

// stageArtifact exports the published refs into a bundle, verifies it, and
// stages it as an immutable artifact.
func stageArtifact(ctx context.Context, repo *gitx.Repo, refSet *gitx.RefSet, stateDir string,
	sequence int64,
) (artifact.Descriptor, error) {
	exportDir := filepath.Join(stateDir, "export", strconv.FormatInt(sequence, 10))
	if err := os.MkdirAll(exportDir, 0o700); err != nil {
		return artifact.Descriptor{}, fmt.Errorf("create export directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(exportDir) }()

	name := fmt.Sprintf("got-%d.bundle", sequence)
	bundlePath := filepath.Join(exportDir, name)
	revs := sortedRefNames(refSet.Refs)
	if err := repo.CreateBundle(ctx, bundlePath, revs, nil); err != nil {
		return artifact.Descriptor{}, err
	}
	if err := repo.Runner.VerifyBundle(ctx, repo.GitDir, bundlePath); err != nil {
		return artifact.Descriptor{}, err
	}
	staging, err := artifact.NewDir(filepath.Join(stateDir, "staging", strconv.FormatInt(sequence, 10)))
	if err != nil {
		return artifact.Descriptor{}, err
	}
	desc, err := staging.Ingest(bundlePath, name)
	if err != nil {
		return artifact.Descriptor{}, err
	}
	torrentPath := desc.Path + ".torrent"
	if err := fsx.WriteFileAtomic(torrentPath, desc.Metainfo, 0o600); err != nil {
		return artifact.Descriptor{}, fmt.Errorf("write metainfo: %w", err)
	}
	return desc, nil
}

// recordPublication signs the snapshot and publishes the pointer last.
func recordPublication(ctx context.Context, opts Options, key *identity.Key, refSet *gitx.RefSet,
	stateDir string, prev *state.Publisher, sequence int64, desc artifact.Descriptor, seeder *torrentx.Seeder,
) (*Result, error) {
	snap, err := buildSnapshot(opts, key, refSet, prev, sequence, desc)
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
	snapshotRel := filepath.Join("snapshots", strconv.FormatInt(sequence, 10)+".json")
	if err := fsx.WriteFileAtomic(filepath.Join(stateDir, snapshotRel), snapshotBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write snapshot: %w", err)
	}
	if err := savePublisherState(stateDir, key, snap, digest, snapshotRel, desc); err != nil {
		return nil, err
	}
	pointerPath, err := pointerPath(opts, stateDir)
	if err != nil {
		return nil, err
	}
	if err := writePointer(pointerPath, stateDir, key, sequence, digest, snapshotRel, desc, seeder.Addrs()); err != nil {
		return nil, err
	}
	return &Result{
		Repository:    key.ID(),
		Sequence:      sequence,
		Snapshot:      snap,
		SnapshotPath:  filepath.Join(stateDir, snapshotRel),
		SnapshotBytes: snapshotBytes,
		Digest:        digest,
		Descriptor:    desc,
		PointerPath:   pointerPath,
		Seeder:        seeder,
	}, nil
}

func buildSnapshot(opts Options, key *identity.Key, refs *gitx.RefSet, prev *state.Publisher,
	sequence int64, desc artifact.Descriptor,
) (*snapshot.Snapshot, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	snap := &snapshot.Snapshot{
		Format:       snapshot.Format,
		Repository:   key.ID(),
		Sequence:     sequence,
		ObjectFormat: snapshot.ObjectFormatSHA1,
		Head:         snapshot.Head{Ref: refs.Head, OID: refs.OID},
		Refs:         refs.Refs,
		Artifacts: []snapshot.Artifact{{
			Kind:          snapshot.KindGitBundle,
			Role:          snapshot.RoleBase,
			InfoHash:      desc.InfoHash,
			SHA256:        desc.SHA256,
			Size:          desc.Size,
			CreationToken: sequence,
		}},
		PublishedAt: now().UTC().Truncate(time.Second).Format(time.RFC3339),
		Extensions:  map[string]json.RawMessage{},
	}
	if prev != nil && prev.SnapshotDigest != "" {
		previous := prev.SnapshotDigest
		snap.Previous = &previous
	}
	if err := snap.Sign(key); err != nil {
		return nil, err
	}
	if err := snap.ValidateFor(key.Public()); err != nil {
		return nil, fmt.Errorf("self-check of the signed snapshot failed: %w", err)
	}
	return snap, nil
}

func savePublisherState(stateDir string, key *identity.Key, snap *snapshot.Snapshot,
	digest, snapshotRel string, desc artifact.Descriptor,
) error {
	record := &state.Publisher{
		Repository:     key.ID(),
		Sequence:       snap.Sequence,
		SnapshotDigest: digest,
		Snapshot:       snapshotRel,
		HeadRef:        snap.Head.Ref,
		HeadOID:        snap.Head.OID,
		Refs:           snap.Refs,
		Artifacts: []state.ArtifactRecord{{
			InfoHash: desc.InfoHash,
			SHA256:   desc.SHA256,
			Size:     desc.Size,
			Role:     snapshot.RoleBase,
			Name:     desc.Name,
			Torrent:  filepath.Join("staging", strconv.FormatInt(snap.Sequence, 10), desc.Name+".torrent"),
		}},
	}
	if err := record.Save(stateDir); err != nil {
		return err
	}
	return nil
}

func pointerPath(opts Options, stateDir string) (string, error) {
	if opts.PointerPath == "" {
		return filepath.Join(stateDir, "pointer.json"), nil
	}
	abs, err := filepath.Abs(opts.PointerPath)
	if err != nil {
		return "", fmt.Errorf("resolve pointer path %s: %w", opts.PointerPath, err)
	}
	return abs, nil
}

// writePointer publishes the mutable pointer last, after the artifacts it names
// are staged, hashed, and seeded.
func writePointer(path, stateDir string, key *identity.Key, sequence int64, digest, snapshotRel string,
	desc artifact.Descriptor, peers []string,
) error {
	dir := filepath.Dir(path)
	snapshotLocation, err := relativeTo(dir, filepath.Join(stateDir, snapshotRel))
	if err != nil {
		return err
	}
	torrentLocation, err := relativeTo(dir, desc.Path+".torrent")
	if err != nil {
		return err
	}
	p := pointer.Pointer{
		Format:         pointer.Format,
		Repository:     key.ID(),
		Sequence:       sequence,
		Snapshot:       snapshotLocation,
		SnapshotSHA256: digest,
		Artifacts:      []pointer.ArtifactLink{{InfoHash: desc.InfoHash, Torrent: torrentLocation}},
		Peers:          peers,
	}
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode pointer: %w", err)
	}
	if err := fsx.WriteFileAtomic(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write pointer: %w", err)
	}
	return nil
}

// relativeTo expresses target relative to dir when that stays inside dir, and
// as an absolute path otherwise, so a pointer outside the state tree still
// names its files precisely.
func relativeTo(dir, target string) (string, error) {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return "", fmt.Errorf("compute pointer location for %s: %w", target, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return target, nil
	}
	return rel, nil
}

// sortedRefNames returns ref names in a stable order so bundle bytes (and thus
// info-hashes) are reproducible for identical ref state.
func sortedRefNames(refs map[string]string) []string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
