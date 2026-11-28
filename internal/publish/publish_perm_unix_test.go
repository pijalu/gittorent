// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package publish_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pijalu/gittorent/internal/publish"
)

// TestInitWritesKey0600 pins the generated key's on-disk mode. Unix-only:
// Windows reports 0666 for any writable file, so there is no 0600 to assert.
func TestInitWritesKey0600(t *testing.T) {
	f := newFixture(t)
	keyPath := filepath.Join(f.gitDir, "got", publish.KeyPath)
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key permissions = %#o, want 0600", perm)
	}
}
