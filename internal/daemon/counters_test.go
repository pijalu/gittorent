// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Cumulative byte counters survive restarts in one simple JSON file
// (counters.json). There is deliberately no database: the file is small,
// human-editable, and rewritten atomically on flush.

func TestCountersRoundTripKeepsFilePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "counters.json")
	if err := saveCountersAtomic(path, 1000, 250); err != nil {
		t.Fatalf("saveCountersAtomic: %v", err)
	}
	up, down, err := loadCounters(path)
	if err != nil {
		t.Fatalf("loadCounters: %v", err)
	}
	if up != 1000 || down != 250 {
		t.Fatalf("counters = (%d, %d), want (1000, 250)", up, down)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat counters file: %v", err)
	}
	// Windows has no POSIX modes (os.Stat reports 0666/0444 only, as with
	// identity key files), so privacy there is an NTFS ACL property.
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("counters file mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestCountersToleratesGarbageAndAbsence(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	if up, down, err := loadCounters(missing); err != nil || up != 0 || down != 0 {
		t.Fatalf("absent counters = (%d, %d, %v), want (0, 0, nil)", up, down, err)
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{ this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if up, down, err := loadCounters(corrupt); err != nil || up != 0 || down != 0 {
		t.Fatalf("corrupt counters = (%d, %d, %v), want tolerant zeros", up, down, err)
	}
}

// TestServeCountersSurviveRestart proves the Statistics contract: counters
// reported after a restart include what the file held before it, and the
// drain writes the file back so a crash loses at most the unflushed deltas.
func TestServeCountersSurviveRestart(t *testing.T) {
	root := t.TempDir()
	if err := saveCountersAtomic(NewLayout(root).Counters, 1000, 250); err != nil {
		t.Fatalf("seed counters file: %v", err)
	}
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	st, err := c.Statistics(context.Background())
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if st.GetVerifiedBytesUploaded() != 1000 || st.GetVerifiedBytesDownloaded() != 250 {
		t.Fatalf("statistics = (%d, %d), want the file's (1000, 250)",
			st.GetVerifiedBytesUploaded(), st.GetVerifiedBytesDownloaded())
	}
	_ = c.Close()
	stopDaemonLocal(t, root)

	up, down, err := loadCounters(NewLayout(root).Counters)
	if err != nil {
		t.Fatalf("load counters after drain: %v", err)
	}
	if up != 1000 || down != 250 {
		t.Fatalf("counters after drain = (%d, %d), want (1000, 250)", up, down)
	}

	// A restarted daemon reports the persisted totals again.
	serveForTestAt(t, root)
	c2 := dialForTest(t, root)
	defer func() { _ = c2.Close() }()
	st2, err := c2.Statistics(context.Background())
	if err != nil {
		t.Fatalf("Statistics after restart: %v", err)
	}
	if st2.GetVerifiedBytesUploaded() != 1000 || st2.GetVerifiedBytesDownloaded() != 250 {
		t.Fatalf("statistics after restart = (%d, %d), want (1000, 250)",
			st2.GetVerifiedBytesUploaded(), st2.GetVerifiedBytesDownloaded())
	}
}

func TestServeCountersTolerateCorruptFileAtStartup(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(NewLayout(root).Counters, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	defer func() { _ = c.Close() }()
	st, err := c.Statistics(context.Background())
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if st.GetVerifiedBytesUploaded() != 0 || st.GetVerifiedBytesDownloaded() != 0 {
		t.Fatalf("statistics over a corrupt file = (%d, %d), want zeros",
			st.GetVerifiedBytesUploaded(), st.GetVerifiedBytesDownloaded())
	}
}
