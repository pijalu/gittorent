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

// TestEngineReleaseRootClosesRootStorage proves the coordinated-prune
// precondition (§9): after ReleaseRoot the engine no longer holds the root's
// file storage, so the prune can delete the directory's files (Windows refuses
// to remove open files) and a re-seed starts from fresh piece completion
// instead of state remembered for files the prune just replaced.
func TestEngineReleaseRootClosesRootStorage(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatalf("create stage: %v", err)
	}
	src := filepath.Join(stage, "repo.bundle")
	data := make([]byte, 8192)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatalf("write source bundle: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(stage, "artifact"))
	if err != nil {
		t.Fatalf("artifact.NewDir: %v", err)
	}
	desc, err := staging.Ingest(src, "a.pack")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	root := staging.Path()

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
	if _, err := engine.Seed(ctx, root, desc.Metainfo); err != nil {
		t.Fatalf("seed: %v", err)
	}

	engine.mu.Lock()
	before := len(engine.storage.byRoot)
	engine.mu.Unlock()
	if before == 0 {
		t.Fatal("precondition: seeding never materialized root storage")
	}

	if _, err := engine.ReleaseRoot(root); err != nil {
		t.Fatalf("ReleaseRoot: %v", err)
	}

	engine.mu.Lock()
	after := len(engine.storage.byRoot)
	engine.mu.Unlock()
	if after != 0 {
		t.Fatalf("root storage still held after ReleaseRoot (%d impls remain)", after)
	}
}
