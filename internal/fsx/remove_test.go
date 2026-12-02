// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fsx_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fsx"
)

// TestRemoveRidesOutSharingViolation pins the Remove contract a coordinated
// prune depends on on Windows: a file held open past the code that closed it
// (antivirus, search indexer, a lingering storage handle) is deleted as soon
// as the holder lets go, within the retry budget. The holder here outlives
// the old 1-second budget on purpose: Go opens files without
// FILE_SHARE_DELETE, so the os.Remove calls really do fail while it holds.
// Unix unlink never blocks on an open file, so the exercise is Windows-only.
func TestRemoveRidesOutSharingViolation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("unix unlink succeeds on an open file; the retry contract is Windows-only")
	}
	path := filepath.Join(t.TempDir(), "held.pack")
	if err := os.WriteFile(path, []byte("held bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()

	removed := make(chan error, 1)
	go func() { removed <- fsx.Remove(path) }()
	// Outlive the historic 10x100ms budget before letting go: the removal
	// must still succeed, not give up with the sharing violation.
	time.Sleep(1500 * time.Millisecond)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil {
		t.Fatalf("Remove gave up while the holder was still releasing: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("held.pack still on disk after Remove (stat err %v)", err)
	}
}
