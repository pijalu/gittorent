// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// logLine turns a test logger into the resolver's one-line warning sink.
func logLine(t *testing.T) func(string) {
	t.Helper()
	return func(line string) { t.Log(line) }
}

// resolvedFixtures is one published repository reachable only through the DHT.
type resolveFixture struct {
	root        string
	cacheRoot   string
	result      *publish.Result
	relay       *Node
	node        *Node
	repoID      string
	torrentPort int
}

// newResolveFixture publishes a worktree, serves it from a loopback torrent
// client, publishes the DHT item, and announces every info-hash. Nothing here
// hands the consumer a pointer, a magnet or a peer address.
func newResolveFixture(t *testing.T) *resolveFixture {
	t.Helper()
	root := t.TempDir()
	repoDir := filepath.Join(root, "source")
	gittest.InitWorktree(t, repoDir, "main")
	if _, err := publish.Init(strings.TrimSpace(gittest.Git(t, repoDir, "rev-parse", "--absolute-git-dir"))); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	result := runPublish(t, repoDir, filepath.Join(root, "pointer.json"))
	cacheRoot := filepath.Join(root, "cache")
	relay := newNode(t, Config{})
	node := newNode(t, Config{Bootstrap: []string{relay.Addr()}})
	fx := &resolveFixture{
		root:        root,
		cacheRoot:   cacheRoot,
		result:      result,
		relay:       relay,
		node:        node,
		repoID:      result.Repository,
		torrentPort: torrentPort(t, result.Seeder.Addrs()),
	}
	fx.publishItem(t)
	fx.announceAll(t)
	return fx
}

func runPublish(t *testing.T, repoDir, pointerPath string) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    repoDir,
		PointerPath: pointerPath,
		Now:         func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	t.Cleanup(result.Seeder.Close)
	return result
}

// publishItem puts the mutable item a consumer resolves first.
func (f *resolveFixture) publishItem(t *testing.T) {
	t.Helper()
	key, err := publish.LoadKey(filepath.Join(f.root, "source", ".git"))
	if err != nil {
		t.Fatalf("load repository key: %v", err)
	}
	item := Item{Sequence: f.result.Sequence, InfoHash: f.result.SnapshotArtifact.InfoHash}
	if err := f.node.Put(testContext(t), key, item); err != nil {
		t.Fatalf("put dht item: %v", err)
	}
}

// announceAll announces the snapshot and every chunk the way `got serve` does, and
// keeps re-announcing until the swarm can find them. A single announce is a traversal
// that may reach nobody — production re-announces on a timer for exactly that reason —
// so the fixture repeats it instead of racing the test that reads the result.
func (f *resolveFixture) announceAll(t *testing.T) {
	t.Helper()
	hashes := append([]string{f.result.SnapshotArtifact.InfoHash}, chunkHashes(f.result)...)
	stops := make([]func(), 0, len(hashes))
	announce := func(hash string) error {
		stop, err := f.node.Announce(hash, f.torrentPort)
		if err != nil {
			return err
		}
		stops = append(stops, stop)
		return nil
	}
	for _, hash := range hashes {
		if err := announce(hash); err != nil {
			t.Fatalf("announce %s: %v", hash, err)
		}
	}
	t.Cleanup(func() {
		for _, stop := range stops {
			stop()
		}
	})
	waitForAnnounce(t, f.node, hashes, announce)
}

// waitForAnnounce blocks until every hash is discoverable, re-announcing the ones that
// are not. It fails with the hash it could not make findable, which is information the
// test that follows could not give.
func waitForAnnounce(t *testing.T, node *Node, hashes []string, announce func(string) error) {
	t.Helper()
	ctx := testContext(t)
	for _, hash := range hashes {
		if err := awaitAnnounce(ctx, node, hash, announce); err != nil {
			t.Fatalf("%v", err)
		}
	}
}

// awaitAnnounce makes one hash findable, or reports why it could not.
func awaitAnnounce(ctx context.Context, node *Node, hash string, announce func(string) error) error {
	deadline := time.Now().Add(announceLandTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		peers, err := node.Peers(ctx, hash)
		if err == nil && len(peers) > 0 {
			return nil
		}
		if err != nil {
			lastErr = err
		}
		time.Sleep(announceLandPoll)
		if err := announce(hash); err != nil {
			return fmt.Errorf("re-announce %s: %w", hash, err)
		}
	}
	return fmt.Errorf("announce for %s never landed (%v): a lookup finds no peers", hash, lastErr)
}

// announceLandTimeout bounds how long the fixture waits for its announces to become
// visible, and announceLandPoll is how often it asks and repeats the announce. Both are
// generous compared with a loopback traversal, so a failure here means the swarm never
// learned the hash.
const (
	announceLandTimeout = 20 * time.Second
	announceLandPoll    = 200 * time.Millisecond
)

func chunkHashes(result *publish.Result) []string {
	hashes := make([]string, 0, len(result.Chunks))
	for _, chunk := range result.Chunks {
		hashes = append(hashes, chunk.InfoHash)
	}
	return hashes
}

// torrentPort extracts the dialable port from the seeder's listen addresses.
func torrentPort(t *testing.T, addrs []string) int {
	t.Helper()
	if len(addrs) == 0 {
		t.Fatal("seeder is not listening")
	}
	_, port, err := net.SplitHostPort(addrs[0])
	if err != nil {
		t.Fatalf("split seeder address %q: %v", addrs[0], err)
	}
	value, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("parse seeder port %q: %v", port, err)
	}
	return value
}

// resolver builds a resolver on the fixture's node and takes ownership of the
// torrent peer it opens: the peer holds the cache's piece-completion database
// open, so a test that forgets it leaves the cache directory locked (and on
// Windows unable to be cleaned up at all).
func (f *resolveFixture) resolver(t *testing.T, warn func(string)) *Resolver {
	t.Helper()
	resolver := &Resolver{
		RepoID:  f.repoID,
		RepoDir: RepoDir(f.cacheRoot, f.repoID),
		DataDir: DataDir(f.cacheRoot, f.repoID),
		Node:    f.node,
		Timeout: discoveryTimeout,
		Warn:    warn,
	}
	t.Cleanup(resolver.closePeer)
	return resolver
}

// TestResolveThroughDHTThenFetch is the M7 acceptance test for name resolution:
// a repository ID alone yields the signed snapshot and then a verified mirror.
func TestResolveThroughDHTThenFetch(t *testing.T) {
	fx := newResolveFixture(t)
	resolver := fx.resolver(t, logLine(t))
	resolved, err := resolver.Resolve(testContext(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Cached {
		t.Fatal("Resolve reported a fresh snapshot as cached")
	}
	if string(resolved.Bytes) != string(fx.result.SnapshotBytes) {
		t.Fatal("Resolve returned different bytes than the publisher signed")
	}
	if len(resolved.Peers) == 0 {
		t.Fatal("Resolve returned no peers for the artifact download")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	got, err := fetch.Fetch(ctx, fetch.Options{
		CacheDir:   fx.cacheRoot,
		Repository: fx.repoID,
		Source:     resolver,
		Timeout:    120 * time.Second,
	})
	if err != nil {
		t.Fatalf("fetch through dht: %v", err)
	}
	t.Cleanup(got.Close)
	if got.Repository != fx.repoID || got.Sequence != fx.result.Sequence {
		t.Fatalf("fetch resolved %s sequence %d, want %s sequence %d",
			got.Repository, got.Sequence, fx.repoID, fx.result.Sequence)
	}
	if got.Digest != fx.result.Digest {
		t.Fatalf("fetch digest = %s, want %s", got.Digest, fx.result.Digest)
	}
	if _, err := os.Stat(filepath.Join(got.MirrorDir, "HEAD")); err != nil {
		t.Fatalf("verified mirror is missing: %v", err)
	}
}

// TestResolveRejectsRollbackAgainstVerifiedState covers §9.7: a stale item never
// replaces work this client already verified, and the cache keeps answering.
func TestResolveRejectsRollbackAgainstVerifiedState(t *testing.T) {
	fx := newResolveFixture(t)
	resolver := fx.resolver(t, logLine(t))
	if _, err := resolver.Resolve(testContext(t)); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	// Pretend this client already verified a higher sequence.
	verified := fx.result.Sequence + 2
	if err := os.MkdirAll(resolver.RepoDir, 0o700); err != nil {
		t.Fatalf("create repo dir: %v", err)
	}
	record := &state.Client{Repository: fx.repoID, Sequence: verified, SnapshotDigest: fx.result.Digest,
		Snapshot: "snapshots/1.json", Mirror: "mirror.git"}
	if err := record.Save(resolver.RepoDir); err != nil {
		t.Fatalf("save client state: %v", err)
	}
	var warned []string
	resolver.Warn = func(line string) { warned = append(warned, line) }
	got, err := resolver.Resolve(testContext(t))
	if err != nil {
		t.Fatalf("Resolve with a stale item: %v", err)
	}
	if !got.Cached {
		t.Fatal("a stale item must be answered from the cache, not accepted")
	}
	if len(warned) == 0 {
		t.Fatal("the stale item was not reported")
	}
	if string(got.Bytes) != string(fx.result.SnapshotBytes) {
		t.Fatal("the cached snapshot is not the one this client verified")
	}
}

// TestResolveWithoutCacheAndStaleItemFails covers the cold-cache half: there is
// nothing to fall back to, so the rollback is fatal.
func TestResolveWithoutCacheAndStaleItemFails(t *testing.T) {
	fx := newResolveFixture(t)
	resolver := fx.resolver(t, nil)
	if err := os.MkdirAll(resolver.RepoDir, 0o700); err != nil {
		t.Fatalf("create repo dir: %v", err)
	}
	record := &state.Client{Repository: fx.repoID, Sequence: fx.result.Sequence + 5, SnapshotDigest: fx.result.Digest}
	if err := record.Save(resolver.RepoDir); err != nil {
		t.Fatalf("save client state: %v", err)
	}
	if _, err := resolver.Resolve(testContext(t)); !errors.Is(err, ErrRollback) {
		t.Fatalf("Resolve = %v, want ErrRollback", err)
	}
}

// TestResolveRejectsEquivocalItem proves §9.5 invariant 2: one sequence pointing
// at two snapshots is fatal, not a tie to break.
//
// The two answers are unconditional: each hostile node replies to every get with
// its own correctly signed item at the same sequence, and the resolver's node is
// bootstrapped from exactly those two, so both are starting nodes and both are
// queried. Publishing the second item through a real node instead would make the
// result depend on whether the traversal happened to reach that node before it
// stalled, which is a property of the network, not of the check (issue #1).
func TestResolveRejectsEquivocalItem(t *testing.T) {
	fx := newResolveFixture(t)
	key, err := publish.LoadKey(filepath.Join(fx.root, "source", ".git"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	sequence := fx.result.Sequence
	first, err := EncodeItem(Item{Sequence: sequence, InfoHash: fx.result.SnapshotArtifact.InfoHash})
	if err != nil {
		t.Fatalf("encode first item: %v", err)
	}
	// The second item is honest-looking in every way that is checked before the
	// comparison: right key, valid signature, same sequence, other info-hash.
	other := strings.Repeat("cd", 20)
	second, err := EncodeItem(Item{Sequence: sequence, InfoHash: other})
	if err != nil {
		t.Fatalf("encode equivocal item: %v", err)
	}
	var key32 [32]byte
	copy(key32[:], key.Public())
	server := func(value []byte) *Node {
		var sig [64]byte
		copy(sig[:], SignItem(key, sequence, value))
		return hostileNode(t, krpc.Return{Bep44Return: krpc.Bep44Return{V: bencode.MustMarshal(value), K: key32, Sig: sig, Seq: ptrInt64(sequence)}})
	}
	one, two := server(first), server(second)
	resolver := fx.resolver(t, logLine(t))
	resolver.Node = newNode(t, Config{Bootstrap: []string{one.Addr(), two.Addr()}})
	if _, err := resolver.Resolve(testContext(t)); !errors.Is(err, ErrEquivocation) {
		t.Fatalf("Resolve = %v, want ErrEquivocation", err)
	}
}

// TestResolverMetainfoForUsesAnnouncedPeers covers the chunk half of discovery:
// an artifact's info dict is fetched from the peers announced for its info-hash.
func TestResolverMetainfoForUsesAnnouncedPeers(t *testing.T) {
	fx := newResolveFixture(t)
	if len(fx.result.Chunks) == 0 {
		t.Fatal("publication has no chunks")
	}
	chunk := fx.result.Chunks[0]
	miBytes, miErr := fx.resolver(t, nil).MetainfoFor(testContext(t), chunk.InfoHash)
	if miErr != nil {
		t.Fatalf("MetainfoFor: %v", miErr)
	}
	if len(miBytes) == 0 {
		t.Fatal("MetainfoFor returned no metainfo")
	}
}

// TestResolveFallsBackToCacheWithoutPeers covers the other §9.7 cache row: the
// item is reachable but nobody serves the bytes, so the verified cache answers.
func TestResolveFallsBackToCacheWithoutPeers(t *testing.T) {
	fx := newResolveFixture(t)
	if _, err := fx.resolver(t, nil).Resolve(testContext(t)); err != nil {
		t.Fatalf("warm the cache: %v", err)
	}
	// A second, empty swarm holds the item but no announcements for its bytes.
	other := newNode(t, Config{})
	peerless := newNode(t, Config{Bootstrap: []string{other.Addr()}})
	key, err := publish.LoadKey(filepath.Join(fx.root, "source", ".git"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	item := Item{Sequence: fx.result.Sequence, InfoHash: fx.result.SnapshotArtifact.InfoHash}
	if err := peerless.Put(testContext(t), key, item); err != nil {
		t.Fatalf("put item: %v", err)
	}
	var warned []string
	resolver := fx.resolver(t, func(line string) { warned = append(warned, line) })
	resolver.Node = peerless
	got, err := resolver.Resolve(testContext(t))
	if err != nil {
		t.Fatalf("Resolve without peers: %v", err)
	}
	if !got.Cached {
		t.Fatal("a peerless item must be answered from the cache")
	}
	if len(warned) == 0 {
		t.Fatal("the peerless item was not reported")
	}
	if string(got.Bytes) != string(fx.result.SnapshotBytes) {
		t.Fatal("the cached snapshot is not the verified one")
	}
}

// TestResolveFallsBackToCacheWhenItemIsMissing covers the §9.7 row where the item
// expired or was withheld: the verified cache answers, labelled as cached.
func TestResolveFallsBackToCacheWhenItemIsMissing(t *testing.T) {
	fx := newResolveFixture(t)
	if _, err := fx.resolver(t, nil).Resolve(testContext(t)); err != nil {
		t.Fatalf("warm the cache: %v", err)
	}
	empty := newNode(t, Config{})
	resolver := fx.resolver(t, func(string) {})
	resolver.Node = empty
	got, err := resolver.Resolve(testContext(t))
	if err != nil {
		t.Fatalf("Resolve with no item: %v", err)
	}
	if !got.Cached {
		t.Fatal("a missing item must be answered from the cache")
	}
	if string(got.Bytes) != string(fx.result.SnapshotBytes) {
		t.Fatal("the cached snapshot is not the verified one")
	}
}

// TestResolveRefusesACorruptedCacheEntry proves the cached fallback is not a
// blind file read: an entry whose bytes no longer hash to the metainfo that was
// stored beside them is skipped, and a cache that holds nothing it can prove
// answers with the lookup's failure instead of tampered bytes.
func TestResolveRefusesACorruptedCacheEntry(t *testing.T) {
	fx := newResolveFixture(t)
	warmer := fx.resolver(t, nil)
	if _, err := warmer.Resolve(testContext(t)); err != nil {
		t.Fatalf("warm the cache: %v", err)
	}
	// Release the peer before tampering: it keeps the data file open, and a
	// Windows test run cannot rewrite an open file.
	warmer.closePeer()
	if !tamperSnapshotDocuments(t, DataDir(fx.cacheRoot, fx.repoID)) {
		t.Fatal("the cache held no snapshot document to tamper with, so the test proves nothing")
	}
	resolver := fx.resolver(t, func(string) {})
	empty := newNode(t, Config{})
	resolver.Node = empty
	if got, err := resolver.Resolve(testContext(t)); err == nil && got.Cached {
		t.Fatal("a corrupted cache entry was served as a verified cache hit")
	}
}

// tamperSnapshotDocuments flips one bit in every snapshot document of a DHT
// cache directory. It returns whether anything was tampered with, so a cache
// that held no document cannot pass the test silently.
func tamperSnapshotDocuments(t *testing.T, dir string) bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dht cache: %v", err)
	}
	tampered := false
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".torrent") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if len(data) == 0 {
			continue
		}
		// The torrent storage promotes completed files to read-only; undo that
		// so the tamper can land.
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatalf("chmod %s: %v", entry.Name(), err)
		}
		data[len(data)-2] ^= 0x01
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("tamper %s: %v", entry.Name(), err)
		}
		tampered = true
	}
	return tampered
}

// TestResolveDoesNotFallBackWhenCancelled proves a cancelled resolution stops: the
// verified cache must not answer a ctrl-C, because "succeeding" from the cache would
// silently ignore the caller's decision. This is the cancellation row of the §9.7
// fallback table; deadlines stay availability and still fall back.
func TestResolveDoesNotFallBackWhenCancelled(t *testing.T) {
	fx := newResolveFixture(t)
	if _, err := fx.resolver(t, nil).Resolve(testContext(t)); err != nil {
		t.Fatalf("warm the cache: %v", err)
	}
	resolver := fx.resolver(t, func(string) {})
	empty := newNode(t, Config{})
	resolver.Node = empty
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := resolver.Resolve(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Resolve = %v, want context.Canceled", err)
	}
	if got.Bytes != nil {
		t.Fatal("a cancelled Resolve served the cached snapshot")
	}
}

// TestResolveDoesNotFallBackOnForgedItem proves integrity failures are never
// downgraded to a cache hit (§9.5 invariant 3).
func TestResolveDoesNotFallBackOnForgedItem(t *testing.T) {
	fx := newResolveFixture(t)
	if _, err := fx.resolver(t, nil).Resolve(testContext(t)); err != nil {
		t.Fatalf("warm the cache: %v", err)
	}
	key, err := publish.LoadKey(filepath.Join(fx.root, "source", ".git"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	value, err := EncodeItem(Item{Sequence: fx.result.Sequence, InfoHash: strings.Repeat("ef", 20)})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	var key32 [32]byte
	copy(key32[:], key.Public())
	var sig [64]byte
	copy(sig[:], SignItem(newKey(t), fx.result.Sequence, value))
	hostile := hostileNode(t, krpc.Return{Bep44Return: krpc.Bep44Return{V: bencode.MustMarshal(value), K: key32, Sig: sig, Seq: ptrInt64(fx.result.Sequence)}})
	resolver := fx.resolver(t, func(string) {})
	resolver.Node = newNode(t, Config{Bootstrap: []string{hostile.Addr()}})
	if _, err := resolver.Resolve(testContext(t)); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("Resolve with a forged item and a warm cache = %v, want ErrUnsigned", err)
	}
}
