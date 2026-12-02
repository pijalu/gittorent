// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/transfer"
)

// fakeAnnouncer records what the engine advertised, so the announce lifecycle
// is asserted without a DHT network: one Announce per seeded info-hash, one
// stop per released one.
type fakeAnnouncer struct {
	mu    sync.Mutex
	ports map[string]int
	stops map[string]int
}

func newFakeAnnouncer() *fakeAnnouncer {
	return &fakeAnnouncer{ports: make(map[string]int), stops: make(map[string]int)}
}

func (f *fakeAnnouncer) Announce(infoHash string, port int) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ports[infoHash] = port
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stops[infoHash]++
		delete(f.ports, infoHash)
	}, nil
}

func (f *fakeAnnouncer) announcePort(infoHash string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	port, ok := f.ports[infoHash]
	return port, ok
}

func (f *fakeAnnouncer) stopCount(infoHash string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stops[infoHash]
}

// TestEngineAnnounceLifecycle proves the engine advertises what it seeds and
// stops advertising what it no longer seeds: registration and release are
// dynamic, and the cancellation of one announcement is per info-hash
// (plan/daemon.md §11, M21).
func TestEngineAnnounceLifecycle(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, artifact.PieceLength+256, "got-1.bundle")
	announcer := newFakeAnnouncer()
	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(root, "engine"),
		ListenAddr: "127.0.0.1:0",
		Announcer:  announcer,
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	defer func() { _ = engine.Close() }()

	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed: %v", err)
	}
	port, ok := announcer.announcePort(desc.InfoHash)
	if !ok {
		t.Fatalf("seed %s was not announced", desc.InfoHash)
	}
	if port != engine.Port() {
		t.Fatalf("seed announced on port %d, engine listens on %d", port, engine.Port())
	}

	// Releasing the only registration unannounces exactly this info-hash.
	if err := engine.Unseed(desc.Metainfo); err != nil {
		t.Fatalf("engine.Unseed 1: %v", err)
	}
	if stops := announcer.stopCount(desc.InfoHash); stops == 0 {
		t.Fatalf("released seed %s was never unannounced", desc.InfoHash)
	}
	if _, ok := announcer.announcePort(desc.InfoHash); ok {
		t.Fatalf("seed %s is still held after its only release", desc.InfoHash)
	}

	// Registering again announces again, and releasing again cancels again.
	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed again: %v", err)
	}
	if _, ok := announcer.announcePort(desc.InfoHash); !ok {
		t.Fatalf("re-seeded %s was not announced again", desc.InfoHash)
	}
	if err := engine.Unseed(desc.Metainfo); err != nil {
		t.Fatalf("engine.Unseed 2: %v", err)
	}
	if stops := announcer.stopCount(desc.InfoHash); stops < 2 {
		t.Fatalf("second release of %s unannounced %d time(s)", desc.InfoHash, stops)
	}
}

// TestEngineKeepsBorrowedDHTNode proves the engine uses a DHT node handed to
// it without owning it: after the engine closes, the node is still alive,
// because a daemon's resolver shares that node and a shutdown must not take
// the discovery owner down from underneath it (the same rule a resolver
// follows for a borrowed node).
func TestEngineKeepsBorrowedDHTNode(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, artifact.PieceLength+128, "got-1.bundle")
	// Two loopback DHT nodes: the second bootstraps from the first, so its
	// traversals have an initial node and a real announce is possible.
	bootstrap, err := dhtx.New(dhtx.Config{ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("dhtx.New bootstrap: %v", err)
	}
	defer func() { _ = bootstrap.Close() }()
	node, err := dhtx.New(dhtx.Config{ListenAddr: "127.0.0.1:0", Bootstrap: []string{bootstrap.Addr()}})
	if err != nil {
		t.Fatalf("dhtx.New borrowed: %v", err)
	}
	defer func() { _ = node.Close() }()

	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(root, "engine"),
		ListenAddr: "127.0.0.1:0",
		Announcer:  node,
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed: %v", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("engine.Close: %v", err)
	}

	// The borrowed node still answers: the engine did not close it.
	stop, err := node.Announce(desc.InfoHash, engine.Port())
	if err != nil {
		t.Fatalf("borrowed DHT node is unusable after engine.Close: %v", err)
	}
	stop()
}
