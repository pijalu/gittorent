// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package identity

import (
	"os"
	"path/filepath"
	"testing"
)

// TestKeyFileMode pins the on-disk mode of a written key and the load-time gate
// that refuses a loosened one. Unix-only: Windows has no 0600, os.Stat reports
// 0666 for any writable file, and the gate is a no-op there by design.
func TestKeyFileMode(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	path := filepath.Join(t.TempDir(), "repository.ed25519")
	if err := key.WriteFile(path); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key permissions %#o, want 0600", perm)
	}
	if _, err := LoadFile(path); err != nil {
		t.Fatalf("LoadFile on a 0600 key: %v", err)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("LoadFile accepted 0644 key, want error")
	}
}
