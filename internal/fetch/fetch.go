// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package fetch implements the consumer half of the got protocol: resolve a
// pointer, verify the signed snapshot, download artifacts over torrents, and
// apply them to a verified bare mirror that is only then served to Git.
//
// Verification order is fixed by plan.md §3.1 and is load-bearing: signature,
// repository/format, sequence monotonicity, artifact info-hash and digest, then
// `git bundle verify` + `git fsck --strict` + exact ref equality.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

// DefaultTimeout bounds one fetch run.
const DefaultTimeout = 5 * time.Minute

var (
	// ErrRepositoryMismatch reports a snapshot that is not for the requested ID.
	ErrRepositoryMismatch = errors.New("snapshot is for a different repository")
	// ErrRefMismatch reports an applied ref set that differs from the signed one.
	ErrRefMismatch = errors.New("applied refs do not match the signed snapshot")
)

// Source resolves the pointer and the metainfo hints that accompany it.
type Source interface {
	// Resolve returns raw snapshot bytes and the peers serving the artifacts.
	Resolve(ctx context.Context) (pointer.Snapshot, error)
	// MetainfoFor returns metainfo bytes for a signed artifact info-hash.
	MetainfoFor(ctx context.Context, infoHash string) ([]byte, error)
}

// Options configures one fetch run.
type Options struct {
	// CacheDir is the repository cache root for this repository.
	CacheDir string
	// Repository is the expected repository ID. Empty accepts whatever the
	// snapshot proves; a non-empty value must match it exactly.
	Repository string
	// Source resolves the pointer.
	Source Source
	// Timeout bounds the whole run.
	Timeout time.Duration
}

// Result reports a completed fetch.
type Result struct {
	Repository string
	Sequence   int64
	Digest     string
	Snapshot   *snapshot.Snapshot
	MirrorDir  string
	// UpToDate reports that the cache already held this exact snapshot, so no
	// artifact was transferred and the mirror was left untouched.
	UpToDate bool
	// Cached reports that the descriptor came from the resolver's offline cache
	// because the publisher could not be reached.
	Cached bool
}

// RepoDir returns the cache directory for a repository ID.
func RepoDir(cacheRoot, repository string) string {
	return filepath.Join(cacheRoot, "repos", repository)
}

// MirrorPath returns the bare mirror path for a repository ID.
func MirrorPath(cacheRoot, repository string) string {
	return filepath.Join(RepoDir(cacheRoot, repository), "mirror.git")
}

// DefaultCacheRoot resolves GOT_CACHE, then the XDG cache directory.
func DefaultCacheRoot() (string, error) {
	if dir := os.Getenv("GOT_CACHE"); dir != "" {
		return dir, nil
	}
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "got"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve cache directory: %w", err)
	}
	return filepath.Join(home, ".cache", "got"), nil
}

// Fetch verifies and applies the published snapshot into the local mirror.
func Fetch(ctx context.Context, opts Options) (*Result, error) {
	if opts.Source == nil {
		return nil, fmt.Errorf("fetch: no pointer source configured")
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(opts.Timeout))
	defer cancel()

	resolved, err := opts.Source.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	snap, digest, err := verify(resolved.Bytes, opts.Repository)
	if err != nil {
		return nil, err
	}
	dir := RepoDir(opts.CacheDir, snap.Repository)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create cache directory %s: %w", dir, err)
	}
	unlock, err := lockRepo(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return apply(ctx, opts, dir, snap, digest, resolved.Peers, resolved.Cached)
}

// apply brings the cache up to the verified snapshot while holding the lock.
func apply(ctx context.Context, opts Options, dir string, snap *snapshot.Snapshot, digest string,
	peers []string, fromCache bool,
) (*Result, error) {
	cached, err := state.LoadClient(dir)
	if err != nil {
		return nil, err
	}
	if err := cached.CheckSequence(snap.Sequence, digest); err != nil {
		return nil, err
	}
	result := &Result{
		Repository: snap.Repository,
		Sequence:   snap.Sequence,
		Digest:     digest,
		Snapshot:   snap,
		MirrorDir:  filepath.Join(dir, "mirror.git"),
		Cached:     fromCache,
	}
	if cached.IsUpToDate(snap.Sequence, digest) {
		if _, err := os.Stat(result.MirrorDir); err == nil {
			result.UpToDate = true
			return result, nil
		}
	}
	if err := downloadArtifacts(ctx, opts, dir, snap, peers); err != nil {
		return nil, err
	}
	if err := buildMirror(ctx, dir, snap, result.MirrorDir); err != nil {
		return nil, err
	}
	if err := persistSnapshot(dir, snap, digest); err != nil {
		return nil, err
	}
	return result, saveClientState(dir, snap, digest)
}

// verify resolves a snapshot's digest and verifies it, returning both.
func verify(data []byte, wantRepository string) (*snapshot.Snapshot, string, error) {
	snap, err := verifySnapshot(data, wantRepository)
	if err != nil {
		return nil, "", err
	}
	digest, err := snap.Digest()
	if err != nil {
		return nil, "", err
	}
	return snap, digest, nil
}

func timeoutOr(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultTimeout
	}
	return d
}

func saveClientState(dir string, snap *snapshot.Snapshot, digest string) error {
	record := &state.Client{
		Repository:     snap.Repository,
		Sequence:       snap.Sequence,
		SnapshotDigest: digest,
		Snapshot:       filepath.Join("snapshots", strconv.FormatInt(snap.Sequence, 10)+".json"),
		Mirror:         "mirror.git",
	}
	return record.Save(dir)
}

// Resolved reports a verified descriptor without downloading artifacts.
type Resolved struct {
	Snapshot *snapshot.Snapshot
	Digest   string
	Peers    []string
	// Cached reports that the resolver served the descriptor from its own cache.
	Cached bool
}

// Resolve verifies a source's snapshot and reports it without downloading
// artifacts. It is the cheap path behind `got resolve`.
func Resolve(ctx context.Context, src Source, wantRepository string) (*Resolved, error) {
	resolved, err := src.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := verifySnapshot(resolved.Bytes, wantRepository)
	if err != nil {
		return nil, err
	}
	digest, err := snap.Digest()
	if err != nil {
		return nil, err
	}
	return &Resolved{Snapshot: snap, Digest: digest, Peers: resolved.Peers, Cached: resolved.Cached}, nil
}

// verifySnapshot decodes and verifies a snapshot against the key its own
// repository ID names, so a forged ID or signature fails together.
func verifySnapshot(data []byte, wantRepository string) (*snapshot.Snapshot, error) {
	snap, err := snapshot.Decode(data)
	if err != nil {
		return nil, err
	}
	if wantRepository != "" && snap.Repository != wantRepository {
		return nil, fmt.Errorf("%w: pointer names %s, requested %s", ErrRepositoryMismatch, snap.Repository, wantRepository)
	}
	pub, err := identity.ParseRepoID(snap.Repository)
	if err != nil {
		return nil, err
	}
	if err := snap.ValidateFor(pub); err != nil {
		return nil, err
	}
	return snap, nil
}

// downloadArtifacts fetches and verifies every artifact the snapshot names.
func downloadArtifacts(ctx context.Context, opts Options, dir string, snap *snapshot.Snapshot, peers []string) error {
	if len(peers) == 0 {
		return fmt.Errorf("fetch: pointer advertises no peers")
	}
	for _, want := range snap.Artifacts {
		if err := downloadArtifact(ctx, opts, dir, want, peers); err != nil {
			return err
		}
	}
	return nil
}

// downloadArtifact fetches one signed artifact after checking its metainfo
// against the signed descriptor.
func downloadArtifact(ctx context.Context, opts Options, dir string, want snapshot.Artifact, peers []string) error {
	if want.Role != snapshot.RoleBase {
		return fmt.Errorf("%w: delta artifact %s is not supported by this build",
			snapshot.ErrUnsupported, want.InfoHash)
	}
	miBytes, err := opts.Source.MetainfoFor(ctx, want.InfoHash)
	if err != nil {
		return err
	}
	if err := checkArtifactMetainfo(miBytes, want); err != nil {
		return err
	}
	dataDir := filepath.Join(dir, "artifacts", want.InfoHash)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create artifact directory: %w", err)
	}
	_, err = torrentx.Download(ctx, torrentx.DownloadSpec{
		DataDir:    dataDir,
		Metainfo:   miBytes,
		Peers:      peers,
		WantSHA256: want.SHA256,
	})
	return err
}

// checkArtifactMetainfo proves the unsigned metainfo describes the signed
// artifact before any bytes are transferred.
func checkArtifactMetainfo(miBytes []byte, want snapshot.Artifact) error {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return err
	}
	if info.InfoHash != want.InfoHash {
		return fmt.Errorf("%w: metainfo info-hash %s does not match signed %s",
			artifact.ErrUnsafeMetainfo, info.InfoHash, want.InfoHash)
	}
	if info.Length != want.Size {
		return fmt.Errorf("%w: metainfo length %d does not match signed size %d",
			artifact.ErrUnsafeMetainfo, info.Length, want.Size)
	}
	return nil
}

// buildMirror applies the signed snapshot to a freshly built bare mirror and
// swaps it into place only after every check passes.
func buildMirror(ctx context.Context, dir string, snap *snapshot.Snapshot, mirrorDir string) error {
	runner, err := gitx.New(ctx)
	if err != nil {
		return err
	}
	staging := fmt.Sprintf("%s.new-%d", mirrorDir, os.Getpid())
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("clear staging mirror: %w", err)
	}
	if err := runner.InitMirror(ctx, staging); err != nil {
		return err
	}
	for _, want := range snap.Artifacts {
		bundlePath, err := findDownloadedBundle(dir, want)
		if err != nil {
			return err
		}
		if err := runner.VerifyBundle(ctx, staging, bundlePath); err != nil {
			return err
		}
		if err := runner.Unbundle(ctx, staging, bundlePath); err != nil {
			return err
		}
	}
	if err := runner.ReconcileRefs(ctx, staging, snap.Head.Ref, snap.Refs); err != nil {
		return err
	}
	if err := runner.Fsck(ctx, staging); err != nil {
		return err
	}
	applied, err := runner.CurrentRefs(ctx, staging)
	if err != nil {
		return err
	}
	if !equalRefs(applied, snap.Refs) {
		return fmt.Errorf("%w: mirror has %d refs, snapshot has %d", ErrRefMismatch, len(applied), len(snap.Refs))
	}
	return swapMirror(staging, mirrorDir)
}

// findDownloadedBundle locates the downloaded bundle for one artifact.
func findDownloadedBundle(dir string, want snapshot.Artifact) (string, error) {
	artifactDir := filepath.Join(dir, "artifacts", want.InfoHash)
	entries, err := os.ReadDir(artifactDir)
	if err != nil {
		return "", fmt.Errorf("read artifact directory for %s: %w", want.InfoHash, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(artifactDir, entry.Name())
		digest, size, err := fsx.HashFile(path)
		if err != nil {
			continue
		}
		if digest == want.SHA256 && size == want.Size {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: no downloaded file matches signed artifact %s", torrentx.ErrArtifactMismatch, want.InfoHash)
}

// swapMirror replaces mirrorDir with staging, restoring the previous mirror if
// the swap fails. A failed fetch therefore never leaves an unusable mirror.
func swapMirror(staging, mirrorDir string) error {
	previous := mirrorDir + ".old"
	if err := os.RemoveAll(previous); err != nil {
		return fmt.Errorf("clear previous mirror backup: %w", err)
	}
	hadPrevious := false
	if _, err := os.Stat(mirrorDir); err == nil {
		if err := os.Rename(mirrorDir, previous); err != nil {
			return fmt.Errorf("set aside previous mirror: %w", err)
		}
		hadPrevious = true
	}
	if err := os.Rename(staging, mirrorDir); err != nil {
		if hadPrevious {
			_ = os.Rename(previous, mirrorDir)
		}
		return fmt.Errorf("install verified mirror: %w", err)
	}
	if hadPrevious {
		_ = os.RemoveAll(previous)
	}
	return nil
}

// persistSnapshot stores the raw snapshot bytes for audit next to the state.
func persistSnapshot(dir string, snap *snapshot.Snapshot, digest string) error {
	data, err := snap.Encode()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "snapshots", strconv.FormatInt(snap.Sequence, 10)+".json")
	if err := fsx.WriteFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("store snapshot %d (digest %s): %w", snap.Sequence, digest, err)
	}
	return nil
}

func equalRefs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, oid := range a {
		if b[name] != oid {
			return false
		}
	}
	return true
}
