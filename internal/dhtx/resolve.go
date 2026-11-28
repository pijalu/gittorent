// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// peerAttempts and peerRetryDelay bound how long a fresh announce is allowed to
// take before a lookup reports an empty swarm. An announce is stored by whatever
// nodes the publisher's traversal reached, and a consumer that arrives moments
// later may still be learning them, so "nobody is seeding" is only reported after
// several traversals — a few seconds, which is invisible against the alternative of
// telling a user their freshly published repository does not exist.
const (
	peerAttempts   = 6
	peerRetryDelay = 400 * time.Millisecond
)

// Resolver turns a repository ID into snapshot bytes and peers using nothing but
// the DHT. It satisfies the consumer source interface `fetch.Source`
// structurally, so `got clone got1…` runs the same verification pipeline as a
// magnet or a pointer file.
//
// Everything it returns is untrusted: the item only names bytes, and the
// signature plus the signed digests still decide what is accepted (§9.4).
type Resolver struct {
	// RepoID is the repository name being resolved; it decodes to the key that
	// authenticates the item.
	RepoID string
	// RepoDir is the verified client state directory for RepoID. Its sequence
	// makes rollback detectable.
	RepoDir string
	// DataDir receives the snapshot torrent.
	DataDir string
	// Node is the DHT participant.
	Node *Node
	// Timeout bounds one transfer when the caller's context has no deadline.
	Timeout time.Duration
	// Peers are explicit peer hints (--peer, GOT_PEERS). They are merged with what
	// discovery answers for the snapshot and for every chunk, so a known address
	// is always enough on its own (§9.6).
	Peers []string
	// Warn receives one line per degraded result (rollback, cache fallback).
	Warn func(string)

	mu        sync.Mutex
	lastPeers []string
	hints     map[string]peerHint
	peer      *torrentx.Peer
	announce  *swarm.Announces
	once      sync.Once
}

// NewResolver starts a DHT node and prepares a resolver for one repository ID,
// taking its discovery settings from the environment.
func NewResolver(cacheRoot, repoID string, timeout time.Duration) (*Resolver, error) {
	cfg, err := FromEnv()
	if err != nil {
		return nil, err
	}
	return NewResolverWith(cfg, cacheRoot, repoID, timeout)
}

// NewResolverWith is NewResolver with explicit discovery settings.
func NewResolverWith(cfg Config, cacheRoot, repoID string, timeout time.Duration) (*Resolver, error) {
	node, err := New(cfg)
	if err != nil {
		return nil, err
	}
	return &Resolver{
		RepoID:  repoID,
		RepoDir: RepoDir(cacheRoot, repoID),
		DataDir: DataDir(cacheRoot, repoID),
		Node:    node,
		Timeout: timeout,
	}, nil
}

// RepoDir is where the consumer keeps verified state for one repository. It
// matches fetch.RepoDir, which owns that layout.
func RepoDir(cacheRoot, repoID string) string {
	return filepath.Join(cacheRoot, "repos", repoID)
}

// DataDir is where snapshot torrents resolved through the DHT are kept.
func DataDir(cacheRoot, repoID string) string {
	return filepath.Join(cacheRoot, "dht", repoID)
}

// Resolve returns the snapshot the repository's mutable item names, downloading
// it as its own torrent so its bytes are bound by piece hashes.
func (r *Resolver) Resolve(ctx context.Context) (pointer.Snapshot, error) {
	item, err := r.Node.Item(ctx, r.RepoID)
	if err != nil {
		return r.itemMissing(err)
	}
	if verified := r.verifiedSequence(); item.Sequence < verified {
		return r.staleItem(item, verified)
	}
	peers, err := r.PeersFor(ctx, item.InfoHash)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if len(peers) == 0 {
		return r.noPeers(item)
	}
	return r.download(ctx, item, peers)
}

// MetainfoFor resolves an artifact's info dict from the peers announced for its
// info-hash. The bytes stay a hint until fetch checks them against the signed
// descriptor.
func (r *Resolver) MetainfoFor(ctx context.Context, infoHash string) ([]byte, error) {
	peers, err := r.peers(ctx, infoHash)
	if err != nil {
		return nil, fmt.Errorf("discover peers for %s: %w", infoHash, err)
	}
	peers = mergePeers(peers, r.rememberedPeers())
	if len(peers) == 0 {
		return nil, fmt.Errorf("%w: no peers announced for %s; ask the publisher to run `got serve`",
			ErrNoItem, infoHash)
	}
	_, miBytes, err := torrentx.Metadata(ctx, torrentx.MetadataSpec{
		DataDir:  r.DataDir,
		InfoHash: infoHash,
		Peers:    peers,
		Timeout:  r.timeout(),
	})
	return miBytes, err
}

// itemMissing answers a rendezvous target with no usable item: integrity failures
// stay fatal, everything else falls back to the verified cache and is reported
// (§9.7). Falling back is a freshness decision, never an acceptance decision.
// Cancellation is the one exception: a caller that cancelled wants to stop, and
// succeeding from the cache would ignore that decision. A deadline is different -
// the lookup simply ran out of time, which is availability - so the cache still
// answers it.
func (r *Resolver) itemMissing(err error) (pointer.Snapshot, error) {
	if errors.Is(err, ErrUnsigned) || errors.Is(err, ErrEquivocation) {
		return pointer.Snapshot{}, r.explain(err)
	}
	if errors.Is(err, context.Canceled) {
		return pointer.Snapshot{}, err
	}
	cached, cacheErr := r.cachedSnapshot()
	if cacheErr != nil {
		return pointer.Snapshot{}, r.explain(err)
	}
	r.warnf("%v: serving the cached snapshot of %s", err, r.RepoID)
	return cached, nil
}

// staleItem answers a rollback: the verified snapshot wins, the stale item is
// reported, and nothing is rewritten (§9.7).
func (r *Resolver) staleItem(item Item, verified int64) (pointer.Snapshot, error) {
	cached, err := r.cachedSnapshot()
	if err != nil {
		return pointer.Snapshot{}, fmt.Errorf("%w: item names sequence %d, this client verified %d",
			ErrRollback, item.Sequence, verified)
	}
	r.warnf("dht item names sequence %d but this client verified %d: serving the cached snapshot",
		item.Sequence, verified)
	return cached, nil
}

// noPeers answers an item whose peers are all gone: an intact cache still
// serves, an empty one fails with the remedy.
func (r *Resolver) noPeers(item Item) (pointer.Snapshot, error) {
	cached, err := r.cachedSnapshot()
	if err == nil {
		r.warnf("no peers announced for %s: serving the cached snapshot", item.InfoHash)
		return cached, nil
	}
	return pointer.Snapshot{}, fmt.Errorf("%w: no peers announced for %s; ask the publisher to run `got serve`",
		ErrNoItem, item.InfoHash)
}

// download fetches the snapshot torrent and cross-checks it against the item.
// The transfer runs on the resolver's own peer, which keeps the snapshot servable
// afterwards: the node that resolved a name can answer the next one.
func (r *Resolver) download(ctx context.Context, item Item, peers []string) (pointer.Snapshot, error) {
	if err := os.MkdirAll(r.DataDir, 0o700); err != nil {
		return pointer.Snapshot{}, fmt.Errorf("create dht cache %s: %w", r.DataDir, err)
	}
	peer, err := r.transferPeer()
	if err != nil {
		return pointer.Snapshot{}, err
	}
	info, miBytes, path, err := peer.FetchByInfoHash(ctx, torrentx.FetchSpec{
		InfoHash: item.InfoHash,
		Peers:    peers,
		Discover: r.discover(item.InfoHash),
		Warn:     r.Warn,
		Timeout:  r.timeout(),
	})
	if err != nil {
		return r.downloadFailed(ctx, item, peers, err)
	}
	if err := crossCheckItem(r.RepoID, item, info); err != nil {
		return pointer.Snapshot{}, err
	}
	data, err := readCachedSnapshot(path, info.Length)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if err := crossCheckDocument(r.RepoID, item, data); err != nil {
		return pointer.Snapshot{}, err
	}
	r.remember(peers)
	r.serve(miBytes)
	return pointer.Snapshot{Bytes: data, Peers: peers}, nil
}

// downloadFailed keeps an intact cache usable and otherwise reports the remedy.
// A stop from the caller is not a download failure at all: cancellation and
// expiry propagate as themselves, never dressed up as "no item", which would
// mislabel them as an answer about the repository.
func (r *Resolver) downloadFailed(ctx context.Context, item Item, peers []string, cause error) (pointer.Snapshot, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return pointer.Snapshot{}, ctxErr
	}
	cached, err := r.cachedSnapshot()
	if err == nil {
		r.warnf("snapshot %s is unreachable from %v: serving the cached snapshot", item.InfoHash, peers)
		return cached, nil
	}
	return pointer.Snapshot{}, fmt.Errorf("fetch snapshot %s from %v: %w", item.InfoHash, peers, cause)
}

// crossCheckItem is the mandatory §9.3 check: the torrent the item names must be
// the snapshot torrent for the sequence the item claims.
func crossCheckItem(repoID string, item Item, info artifact.Info) error {
	if info.InfoHash != item.InfoHash {
		return fmt.Errorf("%w: downloaded %s, item names %s", ErrBadItem, info.InfoHash, item.InfoHash)
	}
	repository, sequence, err := magnet.SplitSnapshotName(info.Name)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadItem, err)
	}
	if repository != repoID || sequence != item.Sequence {
		return fmt.Errorf("%w: item promises %s sequence %d, torrent is %s sequence %d",
			ErrBadItem, repoID, item.Sequence, repository, sequence)
	}
	if info.Length > snapshot.MaxSnapshotBytes {
		return fmt.Errorf("%w: snapshot torrent is %d bytes, limit is %d",
			ErrBadItem, info.Length, snapshot.MaxSnapshotBytes)
	}
	return nil
}

// crossCheckDocument proves the bytes describe the publication the item named.
func crossCheckDocument(repoID string, item Item, data []byte) error {
	snap, err := snapshot.Decode(data)
	if err != nil {
		return err
	}
	if snap.Repository != repoID || snap.Sequence != item.Sequence {
		return fmt.Errorf("%w: item promises %s sequence %d, document is %s sequence %d",
			ErrBadItem, repoID, item.Sequence, snap.Repository, snap.Sequence)
	}
	return nil
}

// cachedSnapshot returns the highest-sequence snapshot already downloaded for
// this repository. A candidate that still has its metainfo beside it is
// re-verified against that torrent's piece hashes before it may answer; one
// without (a cache from an older build) is only bounded and named here, and the
// signature plus the sequence guard the caller runs still refuse anything the
// publisher did not sign.
func (r *Resolver) cachedSnapshot() (pointer.Snapshot, error) {
	entries, err := os.ReadDir(r.DataDir)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	best := pointer.Snapshot{}
	var bestSeq int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		repository, sequence, err := magnet.SplitSnapshotName(name)
		if err != nil || repository != r.RepoID || sequence <= bestSeq {
			continue
		}
		data, err := readCachedSnapshot(filepath.Join(r.DataDir, name), 0)
		if err != nil {
			continue
		}
		if miBytes, err := os.ReadFile(filepath.Join(r.DataDir, name+".torrent")); err == nil {
			// The metainfo is still here, so the binding a download had can be
			// re-checked without a peer. An entry that fails it is skipped, not
			// served.
			if err := artifact.VerifyData(data, miBytes); err != nil {
				continue
			}
		}
		bestSeq = sequence
		best = pointer.Snapshot{Bytes: data, Cached: true}
	}
	if bestSeq == 0 {
		return pointer.Snapshot{}, fmt.Errorf("no cached snapshot for %s in %s", r.RepoID, r.DataDir)
	}
	return best, nil
}

// readCachedSnapshot reads a snapshot file with a hard bound. A non-zero length
// must match exactly, because it came from a torrent.
func readCachedSnapshot(path string, length int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read resolved snapshot %s: %w", path, err)
	}
	if info.Size() > snapshot.MaxSnapshotBytes {
		return nil, fmt.Errorf("%w: snapshot is %d bytes, limit is %d",
			ErrBadItem, info.Size(), snapshot.MaxSnapshotBytes)
	}
	if length != 0 && info.Size() != length {
		return nil, fmt.Errorf("%w: snapshot is %d bytes, torrent says %d",
			ErrBadItem, info.Size(), length)
	}
	return os.ReadFile(path)
}

// verifiedSequence is the highest sequence this client already verified. A
// missing state record means nothing has been verified yet.
func (r *Resolver) verifiedSequence() int64 {
	record, err := state.LoadClient(r.RepoDir)
	if err != nil || record == nil {
		return 0
	}
	return record.Sequence
}

// peers looks up the peers announced for one info-hash, retrying briefly: a
// seeder announces asynchronously, so the first get_peers after a fresh announce
// legitimately comes back empty. An answer from the last couple of seconds is
// reused, because a running transfer polls this while it downloads.
func (r *Resolver) peers(ctx context.Context, infoHash string) ([]string, error) {
	if cached, ok := r.hint(infoHash); ok {
		return cached, nil
	}
	peers, err := r.lookupPeers(ctx, infoHash)
	if err != nil {
		return nil, err
	}
	r.storeHint(infoHash, peers)
	return peers, nil
}

// lookupPeers runs the bounded announce traversal for one info-hash.
func (r *Resolver) lookupPeers(ctx context.Context, infoHash string) ([]string, error) {
	deadline := time.Now().Add(r.timeout())
	var lastErr error
	for attempt := 0; ; attempt++ {
		peers, err := r.Node.Peers(ctx, infoHash)
		if err != nil {
			lastErr = err
		} else if len(peers) > 0 || attempt >= peerAttempts {
			return peers, nil
		}
		if time.Now().After(deadline) {
			return nil, lastErr
		}
		if err := sleepCtx(ctx, peerRetryDelay); err != nil {
			return nil, err
		}
	}
}

// sleepCtx waits for d or until the caller gives up.
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Resolver) timeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return DefaultTimeout
}

// remember keeps the peers that served a verified snapshot, so a chunk lookup
// still has somewhere to ask when get_peers is quiet.
func (r *Resolver) remember(peers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastPeers = append([]string(nil), peers...)
}

func (r *Resolver) rememberedPeers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lastPeers...)
}

func mergePeers(lists ...[]string) []string {
	seen := make(map[string]struct{})
	for _, list := range lists {
		for _, peer := range list {
			seen[peer] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

// warnf reports a degraded result once per resolver.
func (r *Resolver) warnf(format string, args ...any) {
	if r.Warn == nil {
		return
	}
	r.once.Do(func() { r.Warn(fmt.Sprintf(format, args...)) })
}

// explain adds the remedy text to a discovery failure without reclassifying it:
// availability stays availability, integrity stays integrity (§9.5).
func (r *Resolver) explain(err error) error {
	switch {
	case errors.Is(err, ErrNoNode):
		return fmt.Errorf("%w (%v): no DHT node answered; set GOT_DHT_BOOTSTRAP or use a magnet link or --peer",
			ErrNoNode, err)
	case errors.Is(err, ErrUnsigned), errors.Is(err, ErrEquivocation):
		return err
	case errors.Is(err, ErrNoItem):
		return fmt.Errorf("%w: %v (use got::magnet:?xt=urn:btih:… or got serve --pointer to reach this repository)",
			ErrNoItem, err)
	default:
		return fmt.Errorf("resolve %s through the dht: %w", r.RepoID, err)
	}
}

// String renders the resolver's target for logs and errors.
func (r *Resolver) String() string {
	target, _, err := TargetForRepoID(r.RepoID)
	if err != nil {
		return r.RepoID
	}
	return r.RepoID + "@" + strings.ToLower(strconv.Quote(string(target[:])))
}
