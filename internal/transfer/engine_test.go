// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package transfer_test is the M21 ownership/lifetime suite. It proves the
// daemon transfer engine contract on a real loopback BitTorrent connection:
//
//   - A seed registered on the engine outlives any fetch lease taken against
//     it: closing a lease neither drops the torrent nor stops the shared peer,
//     which is the daemon's reason to exist (plan/daemon.md §4).
//   - One engine serves several repositories out of several roots at once.
//   - Unseed is refcounted: the last registration release drops the torrent,
//     and a dropped torrent can be seeded again from the same root.
//   - Seeding the same info-hash from a different root is rejected instead of
//     silently repointing where the daemon serves bytes from.
//   - Engine Close is idempotent, and the engine rejects new work after it.
//
// The direct-mode transfer stack (internal/torrentx, internal/fetch,
// internal/seed) is untouched by this suite by construction: it only imports
// the engine.
package transfer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
	"github.com/pijalu/gittorent/internal/transfer"
)

// stageArtifact stages one artifact of the given size into its own staging
// directory and returns the descriptor plus that directory, which is the root
// the engine seeds from in place (publisher-style).
func stageArtifact(t *testing.T, dir string, size int, name string) (artifact.Descriptor, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
	srcPath := filepath.Join(dir, "repo.bundle")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}
	if err := os.WriteFile(srcPath, data, 0o600); err != nil {
		t.Fatalf("write source bundle: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(dir, "stage"))
	if err != nil {
		t.Fatalf("artifact.NewDir: %v", err)
	}
	desc, err := staging.Ingest(srcPath, name)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return desc, staging.Path()
}

// newEngine opens an engine on a loopback peer with discovery off. The engine
// is closed when the test ends.
func newEngine(t *testing.T, root string) *transfer.Engine {
	t.Helper()
	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(root, "engine"),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

// fetchFrom fetches one descriptor from the engine with a fresh loopback peer,
// proving the engine still serves the bytes after whatever lifetime event the
// test staged.
func fetchFrom(t *testing.T, ctx context.Context, root string, desc artifact.Descriptor, engine *transfer.Engine) {
	t.Helper()
	dir := filepath.Join(root, "consumer", desc.InfoHash)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create consumer dir: %v", err)
	}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: dir})
	if err != nil {
		t.Fatalf("OpenPeer consumer: %v", err)
	}
	defer func() { _ = peer.Close() }()
	got, err := peer.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      engine.Addrs(),
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	})
	if err != nil {
		t.Fatalf("consumer fetch of %s from engine: %v", desc.InfoHash, err)
	}
	if filepath.Base(got) != desc.Name {
		t.Fatalf("consumer fetched %q, want %q", filepath.Base(got), desc.Name)
	}
}

// TestEngineSeedSurvivesLeaseClose is the M21 ownership test: closing a fetch
// lease must not stop the daemon-owned seed. In direct mode the fetch result
// owns its serving peer and closes it; the engine inverts that ownership, so a
// CLI process exiting (or dropping its lease) cannot take the daemon's swarm
// participation with it.
func TestEngineSeedSurvivesLeaseClose(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, artifact.PieceLength*2+1013, "got-1.bundle")
	engine := newEngine(t, filepath.Join(root, "engine"))

	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed: %v", err)
	}

	// A lease on the engine's own seed: in daemon mode this is what a client
	// command holds while `got pull` streams through the daemon.
	lease, err := engine.Fetch(ctx, transfer.FetchSpec{
		Metainfo:   desc.Metainfo,
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	})
	if err != nil {
		t.Fatalf("engine.Fetch: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("lease.Close: %v", err)
	}

	// The seed must still be served by the shared peer: a fresh loopback peer
	// fetches the whole artifact from the engine afterwards.
	fetchFrom(t, ctx, root, desc, engine)
	if hashes := engine.Hashes(); len(hashes) != 1 || hashes[0] != desc.InfoHash {
		t.Fatalf("engine holds %v after lease close, want [%s]", hashes, desc.InfoHash)
	}
}

// TestEngineServesTwoRepositories proves one engine serves two repositories
// from two different roots at once, which is the "seed every repository got
// knows" requirement: the daemon must not be limited to one data directory.
func TestEngineServesTwoRepositories(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	rootA := filepath.Join(root, "repoA")
	rootB := filepath.Join(root, "repoB-cache")
	descA, seedA := stageArtifact(t, rootA, artifact.PieceLength+512, "got-a.bundle")
	descB, seedB := stageArtifact(t, rootB, artifact.PieceLength*3+7919, "got-b.bundle")
	engine := newEngine(t, filepath.Join(root, "engine"))

	if _, err := engine.Seed(ctx, seedA, descA.Metainfo); err != nil {
		t.Fatalf("engine.Seed A: %v", err)
	}
	if _, err := engine.Seed(ctx, seedB, descB.Metainfo); err != nil {
		t.Fatalf("engine.Seed B: %v", err)
	}

	if hashes := engine.Hashes(); len(hashes) != 2 {
		t.Fatalf("engine holds %v, want both info-hashes", hashes)
	}
	fetchFrom(t, ctx, root, descA, engine)
	fetchFrom(t, ctx, root, descB, engine)
}

// TestEngineUnseedIsRefcounted proves registration semantics: seeding twice
// keeps the seed until both holders release, and the last release drops the
// torrent so the engine stops serving (and announcing) it.
func TestEngineUnseedIsRefcounted(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, artifact.PieceLength+777, "got-1.bundle")
	engine := newEngine(t, filepath.Join(root, "engine"))

	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed 1: %v", err)
	}
	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed 2: %v", err)
	}
	if hashes := engine.Hashes(); len(hashes) != 1 || hashes[0] != desc.InfoHash {
		t.Fatalf("engine holds %v after double seed, want [%s]", hashes, desc.InfoHash)
	}

	if err := engine.Unseed(desc.Metainfo); err != nil {
		t.Fatalf("engine.Unseed 1: %v", err)
	}
	if hashes := engine.Hashes(); len(hashes) != 1 {
		t.Fatalf("engine holds %v after one of two releases, want still held", hashes)
	}

	if err := engine.Unseed(desc.Metainfo); err != nil {
		t.Fatalf("engine.Unseed 2: %v", err)
	}
	if hashes := engine.Hashes(); len(hashes) != 0 {
		t.Fatalf("engine holds %v after final release, want empty", hashes)
	}

	// A dropped torrent can be seeded again from the same root.
	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed after drop: %v", err)
	}
	if hashes := engine.Hashes(); len(hashes) != 1 || hashes[0] != desc.InfoHash {
		t.Fatalf("engine holds %v after re-seed, want [%s]", hashes, desc.InfoHash)
	}
}

// TestEngineRejectsConflictingRoot proves the engine never silently repoints a
// seeded info-hash at a different directory: two repositories cannot collide on
// one info-hash's storage without an explicit error.
func TestEngineRejectsConflictingRoot(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, 4096, "got-1.bundle")
	engine := newEngine(t, filepath.Join(root, "engine"))

	if _, err := engine.Seed(ctx, seedPath, desc.Metainfo); err != nil {
		t.Fatalf("engine.Seed: %v", err)
	}
	other := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatalf("create conflicting root: %v", err)
	}
	if _, err := engine.Seed(ctx, other, desc.Metainfo); err == nil {
		t.Fatalf("seeding the same info-hash from a different root succeeded; want conflict error")
	}
}

// TestEngineCloseIsIdempotent proves Close can be called twice safely and that
// the engine refuses new work after it, so a daemon shutdown races nothing.
func TestEngineCloseIsIdempotent(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desc, seedPath := stageArtifact(t, root, 4096, "got-1.bundle")
	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(root, "engine"),
		ListenAddr: "127.0.0.1:0",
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
	if err := engine.Close(); err != nil {
		t.Fatalf("second engine.Close: %v", err)
	}
	if _, err := engine.Seed(ctx, root, desc.Metainfo); err == nil {
		t.Fatalf("Seed after Close succeeded; want error")
	}
}
