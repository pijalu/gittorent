// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package seed_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/seed"
)

// recordingAnnouncer remembers what a node claims to hold.
type recordingAnnouncer struct {
	mu    sync.Mutex
	held  map[string]int
	stops int
}

func newRecordingAnnouncer() *recordingAnnouncer {
	return &recordingAnnouncer{held: make(map[string]int)}
}

func (a *recordingAnnouncer) Announce(infoHash string, port int) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.held[infoHash] = port
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.held, infoHash)
		a.stops++
	}, nil
}

func (a *recordingAnnouncer) hashes() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.held))
	for hash := range a.held {
		out = append(out, hash)
	}
	sort.Strings(out)
	return out
}

// stageCache writes one artifact plus its metainfo into a cache directory the way
// a download does, and returns its descriptor.
func stageCache(t *testing.T, dir string, size int) artifact.Descriptor {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
	src := filepath.Join(t.TempDir(), "payload.bin")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i * 17) % 251)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	staging, err := artifact.NewDir(dir)
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(src, "chunk-"+filepath.Base(filepath.Dir(dir))+".pack")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if err := os.WriteFile(desc.Path+".torrent", desc.Metainfo, 0o600); err != nil {
		t.Fatalf("store metainfo: %v", err)
	}
	return desc
}

// TestScanFindsEveryCacheTorrent proves a cache is served from what it actually
// holds: the shared chunk store and every resolved snapshot directory, including
// the ones a magnet link created.
func TestScanFindsEveryCacheTorrent(t *testing.T) {
	cacheRoot := t.TempDir()
	chunk := stageCache(t, fetch.ChunkDir(cacheRoot), 8192)
	snapshotDHT := stageCache(t, filepath.Join(cacheRoot, "dht", "got1abc"), 4096)
	snapshotMagnet := stageCache(t, filepath.Join(cacheRoot, "magnets", "deadbeef"), 2048)

	groups, err := seed.Scan(cacheRoot)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	found := make(map[string]struct{})
	for _, group := range groups {
		for _, hash := range group.InfoHashes {
			found[hash] = struct{}{}
		}
	}
	for _, want := range []artifact.Descriptor{chunk, snapshotDHT, snapshotMagnet} {
		if _, ok := found[want.InfoHash]; !ok {
			t.Fatalf("Scan missed %s (found %v)", want.InfoHash, found)
		}
	}
}

// TestScanIgnoresEmptyAndBrokenCaches proves an empty or damaged cache is not an
// error: it is a node with nothing to serve yet.
func TestScanIgnoresEmptyAndBrokenCaches(t *testing.T) {
	cacheRoot := t.TempDir()
	groups, err := seed.Scan(cacheRoot)
	if err != nil {
		t.Fatalf("Scan of an empty cache: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("Scan of an empty cache returned %d groups", len(groups))
	}
	// A corrupt metainfo must not stop the rest from being served.
	stageCache(t, fetch.ChunkDir(cacheRoot), 4096)
	brokenDir := filepath.Join(cacheRoot, "dht", "got1broken")
	if err := os.MkdirAll(brokenDir, 0o700); err != nil {
		t.Fatalf("create broken dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "junk.torrent"), []byte("not bencode"), 0o600); err != nil {
		t.Fatalf("write broken metainfo: %v", err)
	}
	groups, err = seed.Scan(cacheRoot)
	if err != nil {
		t.Fatalf("Scan with a broken cache entry: %v", err)
	}
	if len(groups) != 1 || len(groups[0].InfoHashes) != 1 {
		t.Fatalf("Scan = %v, want just the good torrent", groups)
	}
}

// TestServeAnnouncesEverythingHeld is the G10 item 1 acceptance test for a
// consumer cache: every torrent the cache holds is served and announced, and
// stopping deregisters them.
func TestServeAnnouncesEverythingHeld(t *testing.T) {
	cacheRoot := t.TempDir()
	chunk := stageCache(t, fetch.ChunkDir(cacheRoot), 8192)
	snapshot := stageCache(t, filepath.Join(cacheRoot, "dht", "got1abc"), 4096)

	announcer := newRecordingAnnouncer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := seed.Serve(ctx, seed.Options{
		CacheRoot: cacheRoot,
		Announce:  announcer,
		Interval:  time.Hour,
		Warn:      func(line string) { t.Log(line) },
	})
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if err := seed.Check(server); err != nil {
		t.Fatalf("Check on a warm cache: %v", err)
	}
	want := []string{chunk.InfoHash, snapshot.InfoHash}
	sort.Strings(want)
	if got := announcer.hashes(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("announced %v, want %v", got, want)
	}
	if hashes := server.Hashes(); len(hashes) != 2 {
		t.Fatalf("server holds %v, want both torrents", hashes)
	}
	server.Close()
	if left := announcer.hashes(); len(left) != 0 {
		t.Fatalf("Close left %v announced", left)
	}
}

// TestCheckRefusesAnEmptyCache proves a serving command can fail fast with a
// remedy instead of sitting idle and looking broken.
func TestCheckRefusesAnEmptyCache(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := seed.Serve(ctx, seed.Options{CacheRoot: t.TempDir(), Interval: time.Hour})
	if err != nil {
		t.Fatalf("Serve on an empty cache: %v", err)
	}
	defer server.Close()
	if err := seed.Check(server); !errors.Is(err, seed.ErrNothingToServe) {
		t.Fatalf("Check on an empty cache = %v, want ErrNothingToServe", err)
	}
}
