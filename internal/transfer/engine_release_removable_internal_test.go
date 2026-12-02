// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
)

// TestEngineReleaseRootLeavesFilesRemovable pins the storage contract the
// coordinated prune depends on on Windows: after ReleaseRoot nothing in the
// process holds the root's files, so the prune can delete them. The library's
// file storage defaults to a memory-mapped file implementation that keeps its
// mappings for the life of the process — an open mapping is an open file on
// Windows, so a seeded pack could never be pruned. Storage must run its
// classic file IO, whose handles all close with the torrent.
//
// The leak is observable without Windows: on Linux a mapping names its file
// in /proc/self/maps. On Windows the assertion is the one the prune needs —
// the file deletes. macOS can observe neither, so it only runs the sequence.
func logMapped(t *testing.T, path, when string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	maps, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		return
	}
	t.Logf("%s: mapped=%v", when, bytes.Contains(maps, []byte(path)))
}

func TestEngineReleaseRootLeavesFilesRemovable(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("mappable bytes\n"), 512)
	path := filepath.Join(dir, "held.pack")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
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

	// Stage a real artifact over the file and seed it in place from dir, the
	// way a cache root is seeded, then quiesce exactly like a prune does.
	staging, err := artifact.NewDir(filepath.Join(dir, "artifact"))
	if err != nil {
		t.Fatalf("artifact.NewDir: %v", err)
	}
	desc, err := staging.Ingest(path, "held.pack")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if _, err := engine.Seed(ctx, dir, desc.Metainfo); err != nil {
		t.Fatalf("seed: %v", err)
	}
	logMapped(t, path, "while seeded")
	if _, err := engine.ReleaseRoot(dir); err != nil {
		t.Fatalf("ReleaseRoot: %v", err)
	}
	logMapped(t, path, "after ReleaseRoot")

	switch runtime.GOOS {
	case "linux":
		maps, err := os.ReadFile("/proc/self/maps")
		if err != nil {
			t.Fatalf("read maps: %v", err)
		}
		if bytes.Contains(maps, []byte(path)) {
			t.Fatalf("the seeded file is still mapped after ReleaseRoot:\n%s", path)
		}
	case "windows":
		if err := os.Remove(path); err != nil {
			t.Fatalf("seeded file not removable after ReleaseRoot: %v", err)
		}
	default:
		t.Log("no in-process mapping introspection on " + runtime.GOOS + "; sequence ran")
	}
}
