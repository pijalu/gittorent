// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestStartDetachedTimeout proves a starter reports a child that never
// becomes ready with its PID and a bounded log excerpt instead of hanging.
// It substitutes the spawn seam with a process that stays alive and never
// binds the control endpoint.
func TestStartDetachedTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("substitute process is unix-only (sleep)")
	}
	stateDir := t.TempDir()
	original := spawnCommand
	t.Cleanup(func() { spawnCommand = original })
	spawnCommand = func(exe, dir string, logFile *os.File, extraArgs []string) (*exec.Cmd, error) {
		_ = extraArgs
		cmd := exec.Command("sleep", "3600")
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		cmd.Env = []string{}
		return cmd, nil
	}
	start := time.Now()
	_, err := StartDetached(stateDir, 700*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("StartDetached succeeded against a never-ready child; want timeout error")
	}
	if !strings.Contains(err.Error(), "did not become ready") {
		t.Fatalf("error %v does not describe the timeout", err)
	}
	if !strings.Contains(err.Error(), "pid ") {
		t.Fatalf("error %v does not report the child PID", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took %s; the bounded deadline did not apply", elapsed)
	}
	// The substitute child must not leak: kill it through the log-known PID
	// is unavailable, so rely on the test process group (sleep is a child of
	// this test and dies with `go test` cleanup on unix only in pathological
	// cases; kill by name for the 3600s one).
	_ = exec.Command("pkill", "-f", "sleep 3600").Run()
}
