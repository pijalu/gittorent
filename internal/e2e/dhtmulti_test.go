// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
)

// TestE2EDHTMultiSeederClone is the G10 acceptance test: a client that knows only
// a repository ID — no pointer, no magnet, no peer address — clones a publication
// whose chunks no single seeder holds in full.
//
// The swarm is deliberately split. Seeder A is the upstream publisher and holds
// the chunks the fork reused. Seeder B is an ordinary client cache that kept only
// the chunks the fork added plus the fork's snapshot. Both announce over a private
// loopback DHT, and the clone can only complete if it takes bytes from both, which
// is asserted on each seeder's own per-torrent upload counters.
func TestE2EDHTMultiSeederClone(t *testing.T) {
	h := newHarness(t)
	commitRange(t, h.repoDir, "upstream", 0, 16, 300*1024)
	relay := dhtRelay(t)

	// Seeder A: the upstream publisher, announcing everything it holds.
	seederA := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("upstream publish: %v\n%s", err, seederA.output())
	}
	upstream := readPointer(t, h.pointer)

	// The fork: its own repository ID, its own snapshot, sharing the upstream's
	// chunk torrents for the objects it inherited. It publishes but does not
	// announce, so the swarm stays split between A and B.
	forkDir, _, fork, forkPublisher := publishForkProcess(t, h, relay.Addr())
	wantHead := strings.TrimSpace(gittest.Git(t, forkDir, "rev-parse", "HEAD"))

	shared, added := partitionChunks(upstream.Artifacts, fork.Artifacts)
	if len(shared) == 0 || len(added) == 0 {
		t.Fatalf("the fork has %d shared and %d new chunks; the split proves nothing",
			len(shared), len(added))
	}

	// Seeder B: a client cache that cloned the fork over its magnet link and then
	// kept only what A does not have. A partial holder is what the swarm needs.
	seederBCache := filepath.Join(h.root, "seeder-b-cache")
	fillCacheFromMagnet(t, h, forkPublisher, filepath.Join(h.root, "fork-copy"), seederBCache)
	pruneChunks(t, seederBCache, added)
	// B holds real bytes and real metainfo now; the fork publisher has no role
	// left in the swarm, and its announces would blur the split being proven.
	forkPublisher.kill()
	seederB := startProcess(t, envWith(h.gitEnv(), "GOT_CACHE="+seederBCache, "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"seed", "--cache", seederBCache, "--bootstrap", relay.Addr())
	if err := seederB.waitForOutput("torrents ", 60*time.Second); err != nil {
		t.Fatalf("seeder B did not start serving: %v\n%s", err, seederB.output())
	}

	// The consumer: only the fork's repository ID and the relay.
	clientCache := filepath.Join(h.root, "client-cache")
	cloneDir := filepath.Join(h.root, "id-only-clone")
	client := startProcess(t, append(h.dhtEnv(relay.Addr()), "GOT_CACHE="+clientCache),
		filepath.Join(binaries, "got"), "clone", "--bootstrap", relay.Addr(), fork.Repository, cloneDir)
	if err := client.wait(); err != nil {
		t.Fatalf("got clone %s: %v\n%s\nseeder A:\n%s\nseeder B:\n%s",
			fork.Repository, err, client.output(), seederA.output(), seederB.output())
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("clone HEAD = %s, want the fork's signed head %s", head, wantHead)
	}

	// Both seeders must have contributed, and each must have contributed only the
	// chunks it holds. Success alone cannot show that: these are the bytes moved.
	waitForContribution(t, "seeder A", seederA, shared)
	waitForContribution(t, "seeder B", seederB, added)
	t.Logf("seeder A counters:\n%s", formatCounters(uploadCounters(seederA.output())))
	t.Logf("seeder B counters:\n%s", formatCounters(uploadCounters(seederB.output())))
	assertUploaded(t, "seeder A", seederA.output(), shared, added)
	assertUploaded(t, "seeder B", seederB.output(), added, shared)
}

// publishForkProcess publishes a fork of the harness repository through a real
// `got publish` run that puts the DHT item without announcing any torrent.
func publishForkProcess(t *testing.T, h *harness, relay string) (dir, pointerPath string, doc *pointer.Pointer,
	publisher *process,
) {
	t.Helper()
	dir = filepath.Join(h.root, "fork")
	gittest.Clone(t, h.repoDir, dir)
	commitRange(t, dir, "fork", 0, 2, 90*1024)
	gitDir := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--absolute-git-dir"))
	if _, err := publish.Init(gitDir); err != nil {
		t.Fatalf("init fork repository: %v", err)
	}
	pointerPath = filepath.Join(h.root, "fork-pointer.json")
	publisher = startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", dir, "--pointer", pointerPath, "--bootstrap", relay, "--announce=false")
	if err := publisher.waitForOutput("serving; press ctrl-c", 120*time.Second); err != nil {
		t.Fatalf("fork publish: %v\n%s", err, publisher.output())
	}
	doc = readPointer(t, pointerPath)
	waitForItem(t, relay, doc.Repository, 0)
	return dir, pointerPath, doc, publisher
}

// waitForItem waits until a rendezvous target answers with a signed item.
func waitForItem(t *testing.T, relay, repoID string, wantSequence int64) {
	t.Helper()
	node, err := dhtx.New(dhtx.Config{Bootstrap: []string{relay}, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("start dht probe: %v", err)
	}
	defer func() { _ = node.Close() }()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		item, err := node.Item(t.Context(), repoID)
		// A mutable item is keyed by repository, so an earlier publication's
		// item answers too; the sequence tells them apart.
		if err == nil && (wantSequence == 0 || item.Sequence == wantSequence) {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	if wantSequence == 0 {
		t.Fatalf("no signed dht item for %s appeared within 60s", repoID)
	}
	t.Fatalf("dht item for %s never reached sequence %d within 60s", repoID, wantSequence)
}

// fillCacheFromMagnet fills a cache by cloning through the fork's magnet link.
// It is a harness convenience — the claim under test is about the *third* client —
// but it has to be the magnet and not the pointer: only the torrent paths leave a
// snapshot's metainfo in the cache, which is what makes the cache servable.
func fillCacheFromMagnet(t *testing.T, h *harness, publisher *process, cloneDir, cache string) {
	t.Helper()
	link := magnetLine(t, publisher)
	clone := startProcess(t, envWith(h.gitEnv(), "GOT_CACHE="+cache, "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"clone", "--magnet", link, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("fill seeder B's cache: %v\n%s", err, clone.output())
	}
}

// pruneChunks deletes every chunk and chunk torrent a cache holds except the ones
// in keep, so the cache becomes a partial holder on purpose.
func pruneChunks(t *testing.T, cacheRoot string, keep []string) {
	t.Helper()
	dir := filepath.Join(cacheRoot, "chunks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read chunk cache: %v", err)
	}
	kept := make(map[string]struct{}, len(keep))
	for _, hash := range keep {
		kept[hash] = struct{}{}
	}
	remaining := 0
	for _, entry := range chunkTorrents(t, dir, entries) {
		if pruneChunk(t, entry, kept) {
			remaining++
		}
	}
	if remaining != len(keep) {
		t.Fatalf("cache kept %d of the %d chunks it should hold", remaining, len(keep))
	}
}

// chunkTorrents lists the chunk torrent files of a cache directory.
func chunkTorrents(t *testing.T, dir string, entries []os.DirEntry) []string {
	t.Helper()
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".torrent") {
			continue
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	return paths
}

// pruneChunk removes one chunk's bytes and metainfo unless it is kept, and
// reports whether the cache kept it.
func pruneChunk(t *testing.T, path string, kept map[string]struct{}) bool {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Base(path), err)
	}
	info, err := artifact.Parse(data)
	if err != nil {
		t.Fatalf("parse %s: %v", filepath.Base(path), err)
	}
	_, keep := kept[info.InfoHash]
	if keep {
		return true
	}
	for _, name := range []string{path, strings.TrimSuffix(path, ".torrent")} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			t.Fatalf("prune %s: %v", name, err)
		}
	}
	return false
}

// magnetLine extracts the magnet link a publishing command printed.
func magnetLine(t *testing.T, publisher *process) string {
	t.Helper()
	for _, line := range strings.Split(publisher.output(), "\n") {
		if strings.HasPrefix(line, "magnet magnet:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "magnet "))
		}
	}
	t.Fatalf("publisher printed no magnet link:\n%s", publisher.output())
	return ""
}

// partitionChunks splits a fork's artifacts into the ones the upstream published
// and the ones it added, matched by content address.
func partitionChunks(upstream, fork []pointer.ArtifactLink) (shared, added []string) {
	have := make(map[string]struct{}, len(upstream))
	for _, link := range upstream {
		have[link.InfoHash] = struct{}{}
	}
	for _, link := range fork {
		if _, ok := have[link.InfoHash]; ok {
			shared = append(shared, link.InfoHash)
			continue
		}
		added = append(added, link.InfoHash)
	}
	return shared, added
}

// waitForContribution waits until a seeder's counters show it sent bytes for one
// of the torrents it holds. The counters are printed periodically, so a fast
// clone legitimately finishes before the first report.
func waitForContribution(t *testing.T, who string, seeder *process, want []string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		counters := uploadCounters(seeder.output())
		for _, hash := range want {
			if counters[hash] > 0 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s reported no upload for any of %d torrents in 30s\n%s", who, len(want), seeder.output())
}

// assertUploaded proves a seeder moved bytes for the torrents it holds and none
// for the torrents it does not. Every serving command prints `upload <hash>
// <bytes>` as its counters grow, so this reads the counters rather than assuming
// that a successful clone implies a contribution.
func assertUploaded(t *testing.T, who, output string, should, shouldNot []string) {
	t.Helper()
	uploaded := uploadCounters(output)
	contributed := 0
	for _, hash := range should {
		if uploaded[hash] > 0 {
			contributed++
		}
	}
	if contributed == 0 {
		t.Fatalf("%s uploaded nothing for any of its %d torrents; counters:\n%s\noutput:\n%s",
			who, len(should), formatCounters(uploaded), output)
	}
	for _, hash := range shouldNot {
		if uploaded[hash] > 0 {
			t.Fatalf("%s uploaded %d bytes for %s, which it does not hold", who, uploaded[hash], hash)
		}
	}
}

// uploadCounters parses the `upload <hash> <bytes>` lines of a serving command.
func uploadCounters(output string) map[string]int64 {
	counters := make(map[string]int64)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != "upload" {
			continue
		}
		value, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			continue
		}
		if value > counters[fields[1]] {
			counters[fields[1]] = value
		}
	}
	return counters
}

// formatCounters renders counters deterministically for a failure message.
func formatCounters(counters map[string]int64) string {
	lines := make([]string, 0, len(counters))
	for hash, value := range counters {
		lines = append(lines, fmt.Sprintf("  %s %d", hash, value))
	}
	return strings.Join(lines, "\n")
}

// readPointer parses a pointer file into its advertised facts.
func readPointer(t *testing.T, path string) *pointer.Pointer {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pointer %s: %v", path, err)
	}
	doc, err := pointer.Parse(data)
	if err != nil {
		t.Fatalf("parse pointer %s: %v", path, err)
	}
	return doc
}

// TestE2EExplicitPeerNeedsNoDiscovery covers plan.md §9.6's "a known peer always
// works": one address, discovery switched off, and a clone still completes. If
// this ever needs a DHT node, `--peer` has stopped meaning anything.
func TestE2EExplicitPeerAlwaysWorks(t *testing.T) {
	h := newHarness(t)
	commitRange(t, h.repoDir, "pinned", 0, 3, 180*1024)
	publisher := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--offline",
		// Loopback keeps the advertised peer list deterministic: a wildcard
		// bind probes the LAN (primary outbound, UPnP) and can report more
		// than one address depending on the router around the test.
		"--listen", "127.0.0.1:0")
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("offline publish: %v\n%s", err, publisher.output())
	}
	doc := readPointer(t, h.pointer)
	if len(doc.Peers) != 1 {
		t.Fatalf("pointer advertises %d peers, want exactly one", len(doc.Peers))
	}
	wantHead := strings.TrimSpace(h.mustGit(h.repoDir, "rev-parse", "HEAD"))

	// A pointer copy with its peer list emptied: everything must come from --peer.
	pinned := filepath.Join(h.root, "pinned-pointer.json")
	writePointerWithoutPeers(t, h.pointer, pinned)

	cloneDir := filepath.Join(h.root, "pinned-clone")
	clone := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=off", "GOT_CACHE="+filepath.Join(h.root, "pinned-cache")),
		filepath.Join(binaries, "got"), "clone", "--pointer", pinned, "--peer", doc.Peers[0], cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("clone with only --peer: %v\n%s", err, clone.output())
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("clone HEAD = %s, want %s", head, wantHead)
	}
}

// writePointerWithoutPeers copies a pointer with an empty peer list.
func writePointerWithoutPeers(t *testing.T, from, to string) {
	t.Helper()
	doc := readPointer(t, from)
	doc.Peers = nil
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode pointer: %v", err)
	}
	if err := os.WriteFile(to, append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
}
