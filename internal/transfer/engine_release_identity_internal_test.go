// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
)

// TestReleaseRootMatchesCanonicalSpelling pins the coordinated-prune
// handshake (§9) against the one way it could silently release nothing: the
// registry seeds from the canonical spelling of a directory (symlinks
// resolved, which on Windows also expands 8.3 short names), while the prune
// quiesces with the directory spelled the way it was configured. Both are
// the same directory — Go's TempDir is /var/... on macOS and C:\Users\RUNNER~1\...
// on Windows, and the canonical forms are /private/var/... and
// C:\Users\runneradmin\.... Root identity must be the real directory, so
// ReleaseRoot finds what Seed planted whatever spelling each side uses.
func TestReleaseRootMatchesCanonicalSpelling(t *testing.T) {
	dir := t.TempDir()
	staging, err := artifact.NewDir(filepath.Join(dir, "artifact"))
	if err != nil {
		t.Fatalf("artifact.NewDir: %v", err)
	}
	src := filepath.Join(dir, "held.pack")
	if err := os.WriteFile(src, []byte("identity bytes\n"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	desc, err := staging.Ingest(src, "held.pack")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve %s: %v", dir, err)
	}

	engine, err := New(Config{
		DataDir:    filepath.Join(dir, "engine"),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Seed from the canonical spelling the registry stores.
	if _, err := engine.Seed(ctx, canonical, desc.Metainfo); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Quiesce with the configured spelling the prune holds.
	released, err := engine.ReleaseRoot(dir)
	if err != nil {
		t.Fatalf("ReleaseRoot: %v", err)
	}
	if len(released) != 1 {
		t.Fatalf("ReleaseRoot(%s) released %d torrents seeded from %s; the prune would quiesce nothing and delete a live seed's file", dir, len(released), canonical)
	}
}
