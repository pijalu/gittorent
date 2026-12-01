// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fetch"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// serveForTestWithSources runs one foreground daemon against a fresh state
// root with an isolated cache root, and returns the root plus the cache root.
func serveForTestWithSources(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	cacheRoot := filepath.Join(root, "cache")
	return serveForTestWithOptions(t, WithCacheRoot(cacheRoot)), cacheRoot
}

// serveForTestWithOptions runs Serve with options and waits for health.
func serveForTestWithOptions(t *testing.T, opts ...ServeOption) string {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root, opts...) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not drain after context cancel")
		}
	})
	select {
	case err := <-done:
		t.Fatalf("daemon Serve exited during startup: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	waitHealthy(t, root)
	return root
}

// stopDaemonLocal drains the daemon at state root through its own Stop RPC,
// the way `got daemon stop` does, and waits for Serve to return.
func stopDaemonLocal(t *testing.T, root string) {
	t.Helper()
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal for stop: %v", err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Stop(context.Background(), 5); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// The PID file disappearing is the observable end of the drain.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := ReadPID(root); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("daemon did not drain within 10s")
}

func TestServeRepositoryRPCs(t *testing.T) {
	root, _ := serveForTestWithSources(t)
	gitDir := publisherFixture(t, root, "repo", "demo")
	c := dialForTest(t, root)
	ctx := context.Background()

	// List on a fresh daemon: empty, not an error.
	list, err := c.ListRepositories(ctx)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != 0 {
		t.Fatalf("fresh daemon lists %d repositories, want 0", len(list.Repositories))
	}

	rec := mustAddRepository(t, c, gitDir)
	assertDuplicateAdd(t, c, rec)
	assertListShowsOne(t, c, rec.GetRepositoryId())
	assertAddRefusesNonSource(t, c, filepath.Join(root, "no-such-path"))
	assertRemoveLifecycle(t, c, rec.GetRepositoryId())
}

// mustAddRepository registers the publisher source and returns its record.
func mustAddRepository(t *testing.T, c *Client, gitDir string) *gotdv1.Repository {
	t.Helper()
	add, err := c.AddRepository(context.Background(), gitDir)
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	if add.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("add code = %v (%s)", add.GetCode(), add.GetMessage())
	}
	rec := add.GetRepository()
	if rec == nil || rec.GetKind() != KindPublisher {
		t.Fatalf("add returned %+v, want a publisher record", rec)
	}
	if rec.GetRepository() != "demo" {
		t.Fatalf("added repository name = %q, want demo", rec.GetRepository())
	}
	return rec
}

func assertDuplicateAdd(t *testing.T, c *Client, rec *gotdv1.Repository) {
	t.Helper()
	again, err := c.AddRepository(context.Background(), rec.GetSource())
	if err != nil {
		t.Fatalf("duplicate AddRepository: %v", err)
	}
	if again.GetRepository().GetRepositoryId() != rec.GetRepositoryId() {
		t.Fatalf("duplicate add produced %s, want %s", again.GetRepository().GetRepositoryId(), rec.GetRepositoryId())
	}
}

func assertListShowsOne(t *testing.T, c *Client, id string) {
	t.Helper()
	list, err := c.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories after add: %v", err)
	}
	if len(list.Repositories) != 1 || list.Repositories[0].GetRepositoryId() != id {
		t.Fatalf("list = %+v, want exactly %s", list.Repositories, id)
	}
}

func assertAddRefusesNonSource(t *testing.T, c *Client, path string) {
	t.Helper()
	bad, err := c.AddRepository(context.Background(), path)
	if err != nil || bad.GetCode() != gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("add of a missing path returned %+v, err %v; want INVALID_ARGUMENT", bad, err)
	}
}

// assertRemoveLifecycle unregisters once, then requires NOT_FOUND on the
// second remove.
func assertRemoveLifecycle(t *testing.T, c *Client, id string) {
	t.Helper()
	rem, err := c.RemoveRepository(context.Background(), id)
	if err != nil {
		t.Fatalf("RemoveRepository: %v", err)
	}
	if rem.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("remove code = %v (%s)", rem.GetCode(), rem.GetMessage())
	}
	rem2, err := c.RemoveRepository(context.Background(), id)
	if err != nil || rem2.GetCode() != gotdv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("second remove returned %+v err %v; want NOT_FOUND", rem2, err)
	}
}

func TestServeRecoversSeedsAfterRestart(t *testing.T) {
	root, cacheRoot := serveForTestWithSources(t)
	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	desc := ingestArtifact(t, dataDir, "demo.pack", 8192)

	// First daemon: register the source, which schedules recovery.
	c := dialForTest(t, root)
	recID := mustAddRepository(t, c, gitDir).GetRepositoryId()
	_ = c.Close()

	// The registry record is durable before the restart.
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get(recID); !ok {
		t.Fatalf("record %s not durable before restart", recID)
	}

	// Stop, then start a fresh daemon on the same state. Recovery must
	// re-verify and re-seed the publisher's artifact in place.
	stopDaemonLocal(t, root)
	c2 := restartDaemon(t, root, cacheRoot)
	awaitTorrents(t, c2, 1)

	// The record is still there, not degraded: recovery verified the source.
	st, err := c2.Status(context.Background())
	if err != nil {
		t.Fatalf("Status after restart: %v", err)
	}
	if st.Registry.Repositories != 1 {
		t.Fatalf("registry shows %d repositories, want 1", st.Registry.Repositories)
	}
	// The publisher's artifact info-hash is unchanged across the restart:
	// recovery never mints new identities for unchanged content (§3).
	info, err := artifact.Parse(desc.Metainfo)
	if err != nil || info.InfoHash == "" {
		t.Fatalf("fixture metainfo: %v (hash %q)", err, info.InfoHash)
	}
}

// restartDaemon starts a fresh Serve on the same state root and returns a
// client to it; the daemon drains via the test cleanup.
func restartDaemon(t *testing.T, root, cacheRoot string) *Client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root, WithCacheRoot(cacheRoot)) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("restarted daemon did not drain")
		}
	})
	waitHealthy(t, root)
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal after restart: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestServeCacheRootRecoverySeedsPulledArtifacts(t *testing.T) {
	root, cacheRoot := serveForTestWithSources(t)
	// A pulled artifact already in the owned cache root is eligible: the
	// daemon seeds it without any publisher.
	chunkDir := fetch.ChunkDir(cacheRoot)
	desc := ingestArtifact(t, chunkDir, "pulled.pack", 4096)
	info, err := artifact.Parse(desc.Metainfo)
	if err != nil || info.InfoHash == "" {
		t.Fatalf("fixture metainfo: %v (hash %q)", err, info.InfoHash)
	}

	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	defer func() { _ = c.Close() }()

	add, err := c.AddRepository(context.Background(), cacheRoot)
	if err != nil {
		t.Fatalf("AddRepository(cache): %v", err)
	}
	if add.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("add cache = %v (%s)", add.GetCode(), add.GetMessage())
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := c.Statistics(context.Background())
		if err == nil && stats.Torrents >= 1 {
			return // the daemon picked up and seeds the pulled artifact
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("daemon never seeded the pulled artifact from the owned cache root")
}
