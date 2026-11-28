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
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/swarm"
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

// CloseSource releases whatever a resolver opened. Only a discovery-backed source
// holds a socket and a torrent peer; a pointer file keeps nothing open, so it is
// simply not a closer. Leaving that peer to process exit costs the cache lock for
// as long as the process lives, which on Windows means a locked `.torrent.db`
// inside the cache directory.
func CloseSource(source Source) {
	closer, ok := source.(io.Closer)
	if !ok {
		return
	}
	_ = closer.Close()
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
	// Peers are explicit peer hints (--peer, GOT_PEERS). They are merged into the
	// set every artifact dials, so a node that knows one address never needs
	// discovery at all (plan.md §9.6).
	Peers []string
	// Announce, when set, advertises every chunk this run verifies, so a clone
	// is a contribution rather than a pure download (plan.md §9.6). A nil
	// announcer still fetches and still seeds: it just cannot say where.
	Announce swarm.Announcer
	// Warn receives degraded-discovery and serving complaints. Git protocol
	// traffic owns stdout, so a caller passes something that writes to stderr.
	Warn func(string)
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
	// Serving is the peer that fetched the chunks. It keeps serving them after
	// Fetch returns, so a caller that wants to stay useful holds it and closes it
	// when it stops; nil when the run had nothing to transfer.
	Serving *Serving
}

// Close stops the peer a fetch leaves serving. A caller that wants to stay useful
// closes it when it stops being useful, but every caller closes it: the chunk
// cache stays locked while the peer lives, and a locked cache directory cannot
// even be removed on Windows.
func (r *Result) Close() {
	if r == nil || r.Serving == nil {
		return
	}
	r.Serving.Close()
	r.Serving = nil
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
	serving, err := openServing(opts)
	if err != nil {
		return nil, err
	}
	result, err := apply(ctx, opts, serving, dir, snap, digest, resolved.Peers, resolved.Cached)
	if err != nil {
		serving.Close()
		return nil, err
	}
	result.Serving = serving
	return result, nil
}

// apply brings the cache up to the verified snapshot while holding the lock.
func apply(ctx context.Context, opts Options, serving *Serving, dir string, snap *snapshot.Snapshot,
	digest string, peers []string, fromCache bool,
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
			// A cache that already holds the publication is exactly what the
			// swarm needs: serve and announce it without transferring a byte.
			serving.holdAll(ctx)
			return result, nil
		}
	}
	chunks, err := downloadArtifacts(ctx, opts, serving, snap, peers)
	if err != nil {
		return nil, err
	}
	if err := buildMirror(ctx, dir, snap, result.MirrorDir, chunks); err != nil {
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

// ChunkDir returns the content-addressed chunk cache shared by every repository in
// one cache root. Chunk names are content addresses, so a chunk downloaded for one
// repository is already the right bytes for any repository that names it: cloning
// a fork after its upstream transfers only the chunks the fork added.
func ChunkDir(cacheRoot string) string { return filepath.Join(cacheRoot, "chunks") }

// downloadArtifacts fetches and verifies every artifact the snapshot names,
// returning the local path of each one keyed by info-hash.
func downloadArtifacts(ctx context.Context, opts Options, serving *Serving, snap *snapshot.Snapshot,
	peers []string,
) (map[string]string, error) {
	paths := make(map[string]string, len(snap.Artifacts))
	for _, want := range snap.Artifacts {
		path, err := downloadArtifact(ctx, opts, serving, want, peers)
		if err != nil {
			return nil, err
		}
		paths[want.InfoHash] = path
	}
	return paths, nil
}

// downloadArtifact fetches one signed chunk after checking its metainfo against
// the signed descriptor, and skips the transfer when the shared cache already
// holds those exact bytes.
//
// Where the bytes come from is decided per chunk, not once per publication: the
// peer set is the locator's peers merged with discovery for this exact info-hash,
// and discovery stays open for the duration of the transfer. That is what lets
// two seeders with disjoint chunk sets both contribute, and what lets a peer that
// disappears mid-transfer be replaced (§9.6, §9.7).
func downloadArtifact(ctx context.Context, opts Options, serving *Serving, want snapshot.Artifact,
	peers []string,
) (string, error) {
	if want.Role != snapshot.RoleBase {
		return "", fmt.Errorf("%w: delta artifact %s is not supported by this build",
			snapshot.ErrUnsupported, want.InfoHash)
	}
	miBytes, err := opts.Source.MetainfoFor(ctx, want.InfoHash)
	if err != nil {
		return "", err
	}
	info, err := checkArtifactMetainfo(miBytes, want)
	if err != nil {
		return "", err
	}
	dataDir := ChunkDir(opts.CacheDir)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("create chunk cache directory: %w", err)
	}
	dest := filepath.Join(dataDir, info.Name)
	if matchesSigned(dest, want) {
		// The node already holds these bytes: serve and announce them instead of
		// transferring them again.
		serving.hold(ctx, miBytes)
		return dest, nil
	}
	path, err := serving.Peer().Fetch(ctx, torrentx.FetchSpec{
		InfoHash:   want.InfoHash,
		Metainfo:   miBytes,
		Peers:      artifactPeers(ctx, opts, want.InfoHash, peers),
		Discover:   peerDiscovery(opts, want.InfoHash),
		WantSHA256: want.SHA256,
		OnDone:     func(artifact.Info) { serving.hold(ctx, miBytes) },
		Warn:       opts.Warn,
		Timeout:    opts.Timeout,
	})
	if err != nil {
		return "", err
	}
	// Store the metainfo beside the chunk so a later run (or `got seed`) can serve
	// this exact torrent without asking anybody for its info dict.
	if err := writeChunkMetainfo(dataDir, miBytes, want.InfoHash); err != nil {
		warnf(opts.Warn, "%v", err)
	}
	return path, nil
}

// matchesSigned reports whether a cached file is exactly the signed artifact.
func matchesSigned(path string, want snapshot.Artifact) bool {
	digest, size, err := fsx.HashFile(path)
	return err == nil && digest == want.SHA256 && size == want.Size
}

// checkArtifactMetainfo proves the unsigned metainfo describes the signed
// artifact before any bytes are transferred.
func checkArtifactMetainfo(miBytes []byte, want snapshot.Artifact) (artifact.Info, error) {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, err
	}
	if info.InfoHash != want.InfoHash {
		return artifact.Info{}, fmt.Errorf("%w: metainfo info-hash %s does not match signed %s",
			artifact.ErrUnsafeMetainfo, info.InfoHash, want.InfoHash)
	}
	if info.Length != want.Size {
		return artifact.Info{}, fmt.Errorf("%w: metainfo length %d does not match signed size %d",
			artifact.ErrUnsafeMetainfo, info.Length, want.Size)
	}
	return info, nil
}

// buildMirror applies the signed snapshot to a freshly built bare mirror and
// swaps it into place only after every check passes. Each signed chunk is a
// self-contained Git pack, so the mirror is built by handing every pack to
// canonical `git index-pack` and letting Git decide what the objects mean.
func buildMirror(ctx context.Context, dir string, snap *snapshot.Snapshot, mirrorDir string,
	chunks map[string]string,
) error {
	runner, err := gitengine.Open(ctx)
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
	if err := indexChunks(ctx, runner, staging, snap, chunks); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := runner.ReconcileRefs(ctx, staging, snap.Head.Ref, snap.Refs); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := runner.Fsck(ctx, staging); err != nil {
		_ = os.RemoveAll(staging)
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

// indexChunks installs every downloaded chunk into the staging mirror, checking
// each file against the signed digest first: index-pack would happily accept a
// well-formed pack that is not the one the snapshot signed.
func indexChunks(ctx context.Context, runner gitops.Ops, staging string, snap *snapshot.Snapshot,
	chunks map[string]string,
) error {
	for _, want := range snap.Artifacts {
		path := chunks[want.InfoHash]
		if path == "" {
			return fmt.Errorf("%w: chunk %s was not downloaded", torrentx.ErrArtifactMismatch, want.InfoHash)
		}
		if !matchesSigned(path, want) {
			return fmt.Errorf("%w: chunk %s does not match the signed digest", torrentx.ErrArtifactMismatch, want.InfoHash)
		}
		if err := runner.IndexPack(ctx, staging, path); err != nil {
			return err
		}
	}
	return nil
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
