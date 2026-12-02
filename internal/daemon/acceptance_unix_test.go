// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

// Unix crash-model helpers for the M25.1 acceptance suite: SIGKILL delivery,
// liveness polling, and the constrained file-descriptor serve.

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// killPID delivers SIGKILL to the daemon process.
func killPID(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL %d: %v", pid, err)
	}
}

// waitProcessGone polls until pid is no longer a live process.
func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("daemon pid %d did not die after SIGKILL", pid)
}

// serveUnderFileDescriptorBudget lowers RLIMIT_NOFILE to budget, serves a
// daemon, and requires it to answer status; the budget is restored on
// cleanup. This is the M25.1 low file-descriptor failure acceptance.
func serveUnderFileDescriptorBudget(t *testing.T, budget uint64) {
	t.Helper()
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Skipf("Getrlimit unsupported: %v", err)
	}
	if budget > limit.Max {
		t.Skipf("budget %d exceeds the hard limit %d", budget, limit.Max)
	}
	original := limit.Cur
	limit.Cur = budget
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Skipf("Setrlimit refused: %v", err)
	}
	t.Cleanup(func() {
		limit.Cur = original
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit)
	})

	root := filepath.Join(t.TempDir(), "state")
	serveForTestAt(t, root, WithCacheRoot(filepath.Join(t.TempDir(), "cache")))
	c := dialForTest(t, root)
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatalf("Status under %d-fd budget: %v", budget, err)
	}
	if !st.Running {
		t.Fatalf("status under fd budget: %+v, want running", st)
	}
	_ = c.Close()
	stopDaemonLocal(t, root)
}
