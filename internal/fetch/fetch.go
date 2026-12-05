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

	"github.com/pijalu/got/internal/artifact"
	"github.com/pijalu/got/internal/fsx"
	"github.com/pijalu/got/internal/gitengine"
	"github.com/pijalu/got/internal/logx"
	"github.com/pijalu/got/internal/mirror"
	"github.com/pijalu/got/internal/pointer"
	"github.com/pijalu/got/internal/snapshot"
	"github.com/pijalu/got/internal/state"
	"github.com/pijalu/got/internal/swarm"
	"github.com/pijalu/got/internal/torrentx"
)

// DefaultTimeout bounds one fetch run.
const DefaultTimeout = 5 * time.Minute

var (
	// ErrRepositoryMismatch reports a snapshot that is not for the requested ID.
	ErrRepositoryMismatch = errors.New("snapshot is for a different repository")
	// ErrRefMismatch reports an applied ref set that differs from the signed one.
	ErrRefMismatch = errors.New("applied refs do not match the signed snapshot")
	// ErrSnapshotDigest reports snapshot bytes that differ from the digest the
	// locator promised. It runs after the signature verified, so it reports a
	// locator that names bytes its publisher did not sign, not an untrusted one.
	ErrSnapshotDigest = errors.New("snapshot does not match the digest the locator promised")
)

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
	// NoAnnounce is the --no-announce switch: with it set, the serving peer
	// does not announce to trackers either, whatever the metainfo and pointer
	// carriers name.
	NoAnnounce bool
	// Trackers are the announce tiers the locator carried (pointer array,
	// magnet tr=), set by the run from its resolution — never a user flag.
	// They are merged into the serving peer's announce set alongside
	// GOT_TRACKERS (plan/tracker.md §3, §5).
	Trackers [][]string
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

	// releaseCache frees the cache-root shared lock Fetch took for the run; Close
	// releases it only after the serving peer has stopped, because prune takes
	// the same lock exclusively and must never see a peer with files still open.
	releaseCache func()
}

// Close stops the peer a fetch leaves serving and releases the cache-root lock
// the run held. A caller that wants to stay useful closes it when it stops being
// useful, but every caller closes it: while the peer lives the cache is in use —
// the lock keeps prune out, and an open peer would keep Windows from even
// removing the directory.
func (r *Result) Close() {
	if r == nil {
		return
	}
	if r.Serving != nil {
		r.Serving.Close()
		r.Serving = nil
	}
	if r.releaseCache != nil {
		r.releaseCache()
		r.releaseCache = nil
	}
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
//
// The run holds the cache root's shared lock from before the pointer is
// resolved (resolvers write their descriptor caches there too) until the caller
// closes the result: `got cache prune` requests the same lock exclusively, so
// a cache in use cannot have its packs deleted under it.
func Fetch(ctx context.Context, opts Options) (*Result, error) {
	if opts.Source == nil {
		return nil, fmt.Errorf("fetch: no pointer source configured")
	}
	if opts.CacheDir == "" {
		return nil, fmt.Errorf("fetch: no cache directory configured")
	}
	// Explicit hints win; when the caller passed none, the environment's
	// GOT_PEERS applies. The remote-helper route reads it that way already, so
	// an in-process fetch (`got clone` with no git on PATH, whose --peer only
	// exists as an env var by then) would otherwise drop the hint on the floor
	// and starve with the pointer's own addresses dead.
	if len(opts.Peers) == 0 {
		opts.Peers = swarm.FromEnv()
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(opts.Timeout))
	defer cancel()
	logx.Infof("fetch started; cache=%s peer-hints=%d", opts.CacheDir, len(opts.Peers))
	logx.Tracef("resolving snapshot source=%T", opts.Source)
	resolved, cacheUnlock, err := resolveLocked(ctx, opts)
	if err != nil {
		return nil, err
	}
	// The locator's trackers govern every torrent this run mounts: the
	// serving peer announces chunk fetches to the same URLs the snapshot was
	// found through (plan/tracker.md §3 consumer contract).
	opts.Trackers = resolved.Trackers
	cacheHeld := false
	defer func() {
		if !cacheHeld {
			cacheUnlock()
		}
	}()
	snap, digest, err := verify(resolved.Bytes, opts.Repository)
	if err != nil {
		return nil, err
	}
	if err := checkLocatorDigest(resolved, digest); err != nil {
		return nil, err
	}
	logx.Debugf("snapshot verified; repository=%s sequence=%d artifacts=%d cached=%t", snap.Repository, snap.Sequence, len(snap.Artifacts), resolved.Cached)
	dir := RepoDir(opts.CacheDir, snap.Repository)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create cache directory %s: %w", dir, err)
	}
	unlock, err := lockRepo(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	serving, err := openServing(ctx, opts)
	if err != nil {
		return nil, err
	}
	result, err := apply(ctx, opts, serving, dir, snap, digest, resolved.Peers, resolved.Cached)
	if err != nil {
		serving.Close()
		return nil, err
	}
	result.Serving = serving
	result.releaseCache = cacheUnlock
	cacheHeld = true
	logx.Infof("fetch complete; repository=%s sequence=%d up-to-date=%t", result.Repository, result.Sequence, result.UpToDate)
	return result, nil
}

// resolveLocked creates the cache directory, takes the cache's shared lock and
// resolves the locator under it, so a concurrent prune cannot delete the cached
// bytes between the lookup and the read. The caller owns the returned release
// function and must call it exactly once on every path.
func resolveLocked(ctx context.Context, opts Options) (pointer.Snapshot, func(), error) {
	if err := os.MkdirAll(opts.CacheDir, 0o700); err != nil {
		return pointer.Snapshot{}, nil, fmt.Errorf("create cache directory %s: %w", opts.CacheDir, err)
	}
	unlock, err := LockCache(opts.CacheDir, false)
	if err != nil {
		return pointer.Snapshot{}, nil, err
	}
	resolved, err := opts.Source.Resolve(ctx)
	if err != nil {
		unlock()
		return pointer.Snapshot{}, nil, err
	}
	return resolved, unlock, nil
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

// checkLocatorDigest cross-checks the verified snapshot against the digest its
// locator promised, when the locator carries one. A locator is a hint, so this
// is not a trust anchor and never runs before the signature; it only narrows
// what may be applied afterwards. It is what stops a pointer file whose
// snapshot was swapped, truncated or edited from reaching the artifact stage:
// without it those documents fail only after every chunk was transferred, at the
// ref comparison.
func checkLocatorDigest(resolved pointer.Snapshot, digest string) error {
	if resolved.SnapshotSHA256 == "" || resolved.SnapshotSHA256 == digest {
		return nil
	}
	return fmt.Errorf("%w: locator promises %s, snapshot is %s",
		ErrSnapshotDigest, resolved.SnapshotSHA256, digest)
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
	// SnapshotSHA256 is the digest the locator promised, empty when it names none.
	SnapshotSHA256 string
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
	out := &Resolved{Snapshot: snap, Digest: digest, Peers: resolved.Peers, Cached: resolved.Cached,
		SnapshotSHA256: resolved.SnapshotSHA256}
	if err := checkLocatorDigest(resolved, digest); err != nil {
		return nil, err
	}
	return out, nil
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
	if err := snap.ValidateForRepository(); err != nil {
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
// swaps it into place only after every check passes. The mechanics live in
// package mirror; this wrapper only picks the engine.
func buildMirror(ctx context.Context, dir string, snap *snapshot.Snapshot, mirrorDir string,
	chunks map[string]string,
) error {
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return err
	}
	return mirror.Build(ctx, runner, dir, snap, mirrorDir, chunks)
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
