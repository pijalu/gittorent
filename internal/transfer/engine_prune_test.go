// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestEngineReleaseRootQuiescesOnlyThatRoot proves the prune handshake (§9):
// releasing one root stops only its torrents, other roots keep serving, and a
// re-seed restores exactly what was released.
func TestEngineReleaseRootQuiescesOnlyThatRoot(t *testing.T) {
	dir := t.TempDir()
	descA, rootA := stageArtifact(t, filepath.Join(dir, "stageA"), 8192, "a.pack")
	descB, rootB := stageArtifact(t, filepath.Join(dir, "stageB"), 8192, "b.pack")
	engine := newEngine(t, filepath.Join(dir, "engine"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, err := engine.Seed(ctx, rootA, descA.Metainfo); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	if _, err := engine.Seed(ctx, rootB, descB.Metainfo); err != nil {
		t.Fatalf("seed B: %v", err)
	}

	released, err := engine.ReleaseRoot(rootA)
	if err != nil {
		t.Fatalf("ReleaseRoot: %v", err)
	}
	if len(released) != 1 {
		t.Fatalf("released %d metainfos, want 1", len(released))
	}
	if engine.Seeded(descA.InfoHash) != 0 {
		t.Fatal("root A torrent still seeded after ReleaseRoot")
	}
	if engine.Seeded(descB.InfoHash) != 1 {
		t.Fatal("root B torrent must keep serving through root A's prune")
	}

	// Re-seeding after the prune-like quiesce restores root A exactly: same
	// info-hash, same root, no new identity.
	for _, mi := range released {
		if _, err := engine.Seed(ctx, rootA, mi); err != nil {
			t.Fatalf("re-seed after prune: %v", err)
		}
	}
	if engine.Seeded(descA.InfoHash) != 1 {
		t.Fatal("re-seed did not restore root A")
	}

	// Releasing an unknown root is not an error: there was nothing to quiesce.
	if empty, err := engine.ReleaseRoot(filepath.Join(dir, "nowhere")); err != nil || len(empty) != 0 {
		t.Fatalf("ReleaseRoot(unknown) = %v, %v; want empty, nil", empty, err)
	}
}
