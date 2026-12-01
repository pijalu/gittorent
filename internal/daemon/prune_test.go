// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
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
