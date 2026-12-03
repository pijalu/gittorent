// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/torrentx"
)

const (
	// leecherCount is chosen above any plausible per-torrent connection cap, so a cap that
	// is set must be enforced rather than never reached.
	leecherCount = 24
	// peerCap is the per-torrent cap each seeder in this test is given.
	peerCap = 3
	// seederCount is how many machines serve the same publication in this test.
	seederCount = 3
)

// TestE2ESwarmServesManyLeechersAtOnce is the scale claim, made on one host: three seeders
// serve one publication to two dozen consumers cloning at the same moment.
//
// What it asserts, and why each part matters:
//   - every consumer verifies, so concurrency does not corrupt a transfer;
//   - every seeder uploaded bytes, so the swarm spreads instead of funnelling every
//     consumer onto one machine;
//   - no seeder ever held more than its per-torrent peer cap, which is the only observable
//     effect of the cap and the reason it can be trusted on a shared connection.
//
// What it cannot show: real internet scale, where peers sit behind different NATs and
// discovery does the work. That stays in docs/platforms.md as a limitation.
func TestE2ESwarmServesManyLeechersAtOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("swarm test starts 24 consumers")
	}
	h := newHarness(t)
	for i := 0; i < 3; i++ {
		commitFile(t, h.repoDir, fmt.Sprintf("data-%d.bin", i),
			incompressibleBytes(uint64(i+1)*0x9e3779b97f4a7c15, 128*1024), "add swarm fixture")
	}
	result := h.publishWith(torrentx.Limits{PeersPerTorrent: peerCap})

	seeders := startSeeders(t, h, result)
	peers := seederAddrs(t, seeders)
	t.Logf("seeders %v, cap %d/torrent, %d consumers", peers, peerCap, leecherCount)

	peak := watchActivePeers(t, seeders, result.Chunks)

	start := time.Now()
	failures := runLeechers(t, h, peers, result)
	elapsed := time.Since(start)
	if len(failures) != 0 {
		t.Fatalf("%d of %d consumers failed:\n%s", len(failures), leecherCount,
			strings.Join(failures, "\n"))
	}
	t.Logf("%d consumers verified in %s", leecherCount, elapsed.Round(time.Millisecond))

	uploaded := uploadedPerSeeder(seeders, result.Chunks)
	for i, bytes := range uploaded {
		if bytes == 0 {
			t.Fatalf("seeder %d served nothing: the consumers all found one machine", i)
		}
		t.Logf("seeder %d uploaded %d bytes", i, bytes)
	}

	for _, chunk := range result.Chunks {
		if observed := peak[chunk.InfoHash]; observed > peerCap {
			t.Fatalf("torrent %s held %d peers at once, cap is %d", chunk.Name, observed, peerCap)
		}
	}
	t.Logf("peak concurrent peers per torrent stayed within %d", peerCap)
}

// publishWith publishes the harness repository under explicit resource limits.
func (h *harness) publishWith(limits torrentx.Limits) *publish.Result {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    h.repoDir,
		PointerPath: h.pointer,
		TorrentPath: h.torrent,
		Limits:      limits,
		Now:         func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		h.t.Fatalf("publish: %v", err)
	}
	h.result = result
	h.t.Cleanup(result.Seeder.Close)
	return result
}

// startSeeders returns the publisher's seeder plus additional seeders holding the same
// staged artifacts, each under the same peer cap.
func startSeeders(t *testing.T, h *harness, result *publish.Result) []*torrentx.Seeder {
	t.Helper()
	seeders := []*torrentx.Seeder{result.Seeder}
	metainfos := stagedMetainfos(t, result)
	dataDir := filepath.Join(h.root, "other-seeders")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("create seeder data dir: %v", err)
	}
	// The staged packs are content-addressed, so a second seeder can hold the same
	// artifacts by name from a directory of its own; each pack is copied once, not
	// downloaded, because this is the seeding side of a publication.
	copyPacks(t, stagedDataDir(t, result), dataDir)
	for i := 1; i < seederCount; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		seeder, err := torrentx.SeedWithLimits(ctx, dataDir, "",
			torrentx.Limits{PeersPerTorrent: peerCap}, nil, false, false, metainfos...)
		cancel()
		if err != nil {
			t.Fatalf("start seeder %d: %v", i, err)
		}
		t.Cleanup(seeder.Close)
		seeders = append(seeders, seeder)
	}
	return seeders
}

// stagedMetainfos reads the torrent documents the publisher staged; an additional seeder
// needs them to serve the same info-hashes.
func stagedMetainfos(t *testing.T, result *publish.Result) [][]byte {
	t.Helper()
	dataDir := stagedDataDir(t, result)
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("read staged data dir %s: %v", dataDir, err)
	}
	var out [][]byte
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".torrent") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dataDir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		out = append(out, body)
	}
	if len(out) < len(result.Chunks)+1 {
		t.Fatalf("staged %d torrents for %d chunks plus a snapshot", len(out), len(result.Chunks))
	}
	return out
}

// stagedDataDir is where a publisher keeps its packs and their torrent documents.
func stagedDataDir(t *testing.T, result *publish.Result) string {
	t.Helper()
	if len(result.Chunks) == 0 {
		t.Fatal("publication staged no chunks")
	}
	return filepath.Dir(result.Chunks[0].Path)
}

// copyPacks copies every pack and torrent document into dir.
func copyPacks(t *testing.T, from, to string) {
	t.Helper()
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatalf("read %s: %v", from, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(from, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(to, entry.Name()), body, 0o644); err != nil {
			t.Fatalf("write %s: %v", entry.Name(), err)
		}
	}
}

// seederAddrs returns one dialable address per seeder.
func seederAddrs(t *testing.T, seeders []*torrentx.Seeder) []string {
	t.Helper()
	var out []string
	for i, seeder := range seeders {
		addrs := seeder.Addrs()
		if len(addrs) == 0 {
			t.Fatalf("seeder %d announced no address", i)
		}
		for _, addr := range addrs {
			if strings.HasPrefix(addr, "0.0.0.0") || strings.HasPrefix(addr, "127.") {
				t.Fatalf("seeder %d announced %q, which no other machine can dial", i, addr)
			}
		}
		out = append(out, addrs[0])
	}
	return out
}

// watchActivePeers samples every seeder while the consumers run and returns the highest
// connection count observed per info-hash.
func watchActivePeers(t *testing.T, seeders []*torrentx.Seeder, chunks []artifact.Descriptor) map[string]int {
	t.Helper()
	var mu sync.Mutex
	peak := make(map[string]int)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sampleUntilDone(done, &mu, seeders, chunks, peak)
	}()
	t.Cleanup(func() {
		close(done)
		wg.Wait()
	})
	return peak
}

// sampleUntilDone samples the seeders until done closes, keeping the highest value seen.
func sampleUntilDone(done <-chan struct{}, mu *sync.Mutex, seeders []*torrentx.Seeder,
	chunks []artifact.Descriptor, peak map[string]int) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			mu.Lock()
			recordPeers(seeders, chunks, peak)
			mu.Unlock()
		}
	}
}

// recordPeers updates the per-info-hash peak with the current sample.
func recordPeers(seeders []*torrentx.Seeder, chunks []artifact.Descriptor, peak map[string]int) {
	for _, seeder := range seeders {
		for _, chunk := range chunks {
			if n := seeder.ActivePeers(chunk.InfoHash); n > peak[chunk.InfoHash] {
				peak[chunk.InfoHash] = n
			}
		}
	}
}

// uploadedPerSeeder reports the payload bytes each seeder contributed.
func uploadedPerSeeder(seeders []*torrentx.Seeder, chunks []artifact.Descriptor) []int64 {
	out := make([]int64, len(seeders))
	for i, seeder := range seeders {
		for _, chunk := range chunks {
			out[i] += seeder.Uploaded(chunk.InfoHash)
		}
	}
	return out
}

// runLeechers starts every consumer at once and returns one failure line per clone that
// did not verify.
func runLeechers(t *testing.T, h *harness, peers []string, result *publish.Result) []string {
	t.Helper()
	var wg sync.WaitGroup
	results := make([]string, leecherCount)
	for i := 0; i < leecherCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = cloneOnce(h, i, peers, result)
		}(i)
	}
	wg.Wait()
	var failures []string
	for _, line := range results {
		if line != "" {
			failures = append(failures, line)
		}
	}
	return failures
}

// cloneOnce runs the real CLI for one consumer: its own cache, a real `git clone` through
// the remote helper, and a check that the result equals the publication.
func cloneOnce(h *harness, index int, peers []string, result *publish.Result) string {
	dir := filepath.Join(h.root, fmt.Sprintf("leecher-%02d", index))
	cache := filepath.Join(h.root, fmt.Sprintf("cache-%02d", index))
	cmd := exec.Command(filepath.Join(binaries, "got"), "clone", "--packed", result.Packed,
		"--peer", strings.Join(peers, ","), "--offline", dir)
	cmd.Dir = h.root
	cmd.Env = envWith(os.Environ(), "GOT_CACHE="+cache, "GOT_DHT=off", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Sprintf("leecher %02d: %v\n%s", index, err, out)
	}
	env := envWith(h.gitEnv(), "GOT_CACHE="+cache)
	if _, err := gitWithEnv(dir, env, "fsck", "--strict", "--no-dangling"); err != nil {
		return fmt.Sprintf("leecher %02d: fsck: %v", index, err)
	}
	head, err := gitWithEnv(dir, env, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Sprintf("leecher %02d: rev-parse: %v", index, err)
	}
	if strings.TrimSpace(head) != strings.TrimSpace(gittest.Git(h.t, h.repoDir, "rev-parse", "HEAD")) {
		return fmt.Sprintf("leecher %02d: HEAD %s is not the published commit", index, strings.TrimSpace(head))
	}
	return ""
}

// gitWithEnv runs git in dir under env and returns its combined output.
func gitWithEnv(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}
