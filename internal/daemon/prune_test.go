// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/pijalu/got/internal/cache"
	"github.com/pijalu/got/internal/fetch"
	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
	"github.com/pijalu/got/internal/publish"
	"github.com/pijalu/got/internal/state"
)

// TestServePruneCoordinatesWithSeeds proves §9's mediation: a daemon serving
// seeds from the owned cache root can still prune it — the daemon quiesces
// the affected torrents, releases the directory to the exclusive prune, and
// re-seeds what survived. A prune must never deadlock against the daemon and
// must never delete a publisher's in-place data.
func TestServePruneCoordinatesWithSeeds(t *testing.T) {
	root, cacheRoot := serveForTestWithSources(t)

	// A publisher artifact seeded in place (never copied into the cache), and
	// a pulled artifact in the owned cache root.
	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publishDataDir(gitDir)
	ingestArtifact(t, dataDir, "demo.pack", 8192)
	ingestArtifact(t, fetch.ChunkDir(cacheRoot), "pulled.pack", 4096)

	c := dialForTest(t, root)
	addSource(t, c, gitDir)
	addSource(t, c, cacheRoot)
	awaitTorrents(t, c, 2)

	// Dry run: nothing is deleted, the handshake completes.
	if _, err := PruneCacheLocal(context.Background(), root, 1, true); err != nil {
		t.Fatalf("dry prune: %v", err)
	}

	// Real prune: completes without deadlock and reports the removal.
	res, err := PruneCacheLocal(context.Background(), root, 1, false)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if res.Bytes == 0 || len(res.Removals) == 0 {
		t.Fatalf("prune removed nothing (%d bytes, %d removals); the unreferenced cached pack should have gone", res.Bytes, len(res.Removals))
	}
	if _, err := os.Stat(filepath.Join(dataDir, "demo.pack")); err != nil {
		t.Fatalf("prune touched publisher data: %v", err)
	}

	// After the prune the publisher seed is still served (it never left).
	awaitTorrents(t, c, 1)
}

// TestServePruneRootUsesSelectedCache proves that --cache cannot be
// silently retargeted to the daemon's startup root. The selected second cache
// is quiesced and pruned, the startup cache keeps serving, and the RPC report
// retains the same per-file sizes and reasons as direct cache.Prune.
func TestServePruneRootUsesSelectedCache(t *testing.T) {
	root, startupCache := serveForTestWithSources(t)
	startup := ingestArtifact(t, fetch.ChunkDir(startupCache), "startup.pack", 4096)
	selectedCache := filepath.Join(root, "selected-cache")
	selected := ingestArtifact(t, fetch.ChunkDir(selectedCache), "selected.pack", 8192)

	c := dialForTest(t, root)
	addSource(t, c, startupCache)
	addSource(t, c, selectedCache)
	awaitTorrents(t, c, 2)

	res, err := PruneCacheRootLocal(context.Background(), root, selectedCache, 1, false)
	if err != nil {
		t.Fatalf("prune selected cache: %v", err)
	}
	checkSelectedPruneReport(t, res, selectedCache)
	if _, err := os.Stat(filepath.Join(fetch.ChunkDir(selectedCache), selected.Name)); !os.IsNotExist(err) {
		t.Fatalf("selected pack still exists after prune: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fetch.ChunkDir(startupCache), startup.Name)); err != nil {
		t.Fatalf("selected prune touched the startup cache: %v", err)
	}
	stats, err := c.Statistics(context.Background())
	if err != nil || stats.Torrents != 1 {
		t.Fatalf("daemon seeds after selected prune = %+v, %v; want only the startup pack", stats, err)
	}
}

func checkSelectedPruneReport(t *testing.T, res cache.PruneResult, selectedCache string) {
	t.Helper()
	if res.Bytes == 0 || len(res.Removals) == 0 || res.Kept == nil {
		t.Fatalf("selected prune returned an incomplete report: %+v", res)
	}
	for _, removal := range res.Removals {
		rel, relErr := filepath.Rel(selectedCache, removal.Path)
		if relErr != nil || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			t.Errorf("removal escaped selected cache %s: %s", selectedCache, removal.Path)
		}
		if removal.Bytes == 0 || removal.Reason != "chunk pack no retained snapshot references" {
			t.Errorf("removal lost size or reason: %+v", removal)
		}
	}
}

// TestPruneWithLocalWithoutDaemonUsesDirectCache keeps the ordinary offline
// behavior: no endpoint means no RPC and the existing exclusive cache prune.
func TestPruneWithLocalWithoutDaemonUsesDirectCache(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	desc := ingestArtifact(t, fetch.ChunkDir(cacheRoot), "offline.pack", 4096)
	res, err := PruneCacheWithLocal(context.Background(), filepath.Join(t.TempDir(), "absent"), cacheRoot, 1, false)
	if err != nil {
		t.Fatalf("direct prune without daemon: %v", err)
	}
	if len(res.Removals) == 0 {
		t.Fatal("direct prune without daemon removed nothing")
	}
	if _, err := os.Stat(filepath.Join(fetch.ChunkDir(cacheRoot), desc.Name)); !os.IsNotExist(err) {
		t.Fatalf("offline pack still exists: %v", err)
	}
}

// TestPruneWithLocalRefusesIncompatibleDaemon never turns a protocol mismatch
// into an uncoordinated deletion merely because coordination was unavailable.
func TestPruneWithLocalRefusesIncompatibleDaemon(t *testing.T) {
	stateDir := t.TempDir()
	startIncompatibleDaemon(t, stateDir)
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	desc := ingestArtifact(t, fetch.ChunkDir(cacheRoot), "protected.pack", 4096)

	_, err := PruneCacheWithLocal(context.Background(), stateDir, cacheRoot, 1, false)
	if !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("prune with incompatible daemon: %v, want ErrProtocolMismatch", err)
	}
	if _, statErr := os.Stat(filepath.Join(fetch.ChunkDir(cacheRoot), desc.Name)); statErr != nil {
		t.Fatalf("failed coordination fell back to deleting the pack: %v", statErr)
	}
}

// TestPruneWithLocalDoesNotFallbackAfterRPCFailure models an older but healthy
// daemon: health succeeds, PruneRoot is unimplemented, and the file must stay.
func TestPruneWithLocalDoesNotFallbackAfterRPCFailure(t *testing.T) {
	stateDir := t.TempDir()
	startLegacyPruneControl(t, stateDir)
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	desc := ingestArtifact(t, fetch.ChunkDir(cacheRoot), "protected.pack", 4096)

	_, err := PruneCacheWithLocal(context.Background(), stateDir, cacheRoot, 1, false)
	if err == nil || !strings.Contains(err.Error(), "coordinated prune") {
		t.Fatalf("prune RPC failure = %v, want the coordinated RPC error", err)
	}
	if _, statErr := os.Stat(filepath.Join(fetch.ChunkDir(cacheRoot), desc.Name)); statErr != nil {
		t.Fatalf("RPC failure fell back to deleting the pack: %v", statErr)
	}
}

// legacyPruneServer is healthy and protocol-compatible but predates PruneRoot.
// Its embedded implementation returns Unimplemented for that one RPC.
type legacyPruneServer struct {
	gotdv1.UnimplementedDaemonServer
}

func (s *legacyPruneServer) Health(context.Context, *gotdv1.HealthRequest) (*gotdv1.HealthReply, error) {
	return &gotdv1.HealthReply{Protocol: ProtocolVersion, Version: "legacy", Pid: int32(os.Getpid()), Ready: true}, nil
}

func startLegacyPruneControl(t *testing.T, stateDir string) {
	t.Helper()
	l := NewLayout(stateDir)
	if err := os.MkdirAll(filepath.Dir(l.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	li, cleanup, err := listenLocal(stateDir)
	if err != nil {
		t.Fatalf("bind legacy control socket: %v", err)
	}
	t.Cleanup(cleanup)
	srv := grpc.NewServer()
	gotdv1.RegisterDaemonServer(srv, &legacyPruneServer{})
	go func() { _ = srv.Serve(li) }()
	t.Cleanup(srv.Stop)
}

// dialForTest connects to the daemon under state root.
func dialForTest(t *testing.T, root string) *Client {
	t.Helper()
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// addSource registers one source, requiring success.
func addSource(t *testing.T, c *Client, path string) {
	t.Helper()
	add, err := c.AddRepository(context.Background(), path)
	if err != nil || add.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("add %s: %v (%s)", path, err, add.GetMessage())
	}
}

// awaitTorrents polls statistics until the daemon serves at least want
// torrents, failing when it never gets there.
func awaitTorrents(t *testing.T, c *Client, want int32) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if stats, err := c.Statistics(context.Background()); err == nil && stats.Torrents >= want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	stats, err := c.Statistics(context.Background())
	t.Fatalf("daemon never served %d torrents: %v (%+v)", want, err, stats)
}

// publishDataDir is the in-place publisher seeding directory.
func publishDataDir(gitDir string) string {
	return publish.DataDir(state.PublisherDir(gitDir))
}
