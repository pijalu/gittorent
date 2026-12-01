// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

// M25 operational acceptance (plan/daemon.md §11 M25.1–M25.2): the
// service-wrapper foreground unit drains on its termination signal, a killed
// daemon's state is recovered by the next start (soaked over repeated
// cycles), an unwritable state root fails startup cleanly instead of leaving
// debris, and a low file-descriptor budget still yields a working daemon.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// TestForegroundSignalDrainReleasesState is the service-wrapper contract:
// `got daemon start --foreground` is the unit launchd/systemd/Windows service
// managers run, and the termination signal they send must produce the same
// clean drain an explicit stop does — PID file gone, state reusable.
func TestForegroundSignalDrainReleasesState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signal delivery is managed by the service manager on Windows")
	}
	if testing.Short() {
		t.Skip("foreground drain needs the real binary and a live serve")
	}
	bin := buildGot(t)
	root := stateDirForTest(t)
	waitDaemonExitAt(t, root)

	cmd := exec.Command(bin, "daemon", "start", "--foreground")
	cmd.Env = append(os.Environ(), "GOT_DAEMON_STATE_DIR="+root, "GOT_DHT=off")
	if err := cmd.Start(); err != nil {
		t.Fatalf("foreground start: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	waitHealthy(t, root)
	pid, err := ReadPID(root)
	if err != nil {
		t.Fatalf("ReadPID while foreground daemon serves: %v", err)
	}
	if pid != cmd.Process.Pid {
		t.Fatalf("PID file says %d, foreground process is %d", pid, cmd.Process.Pid)
	}

	// The signal a service manager sends: the drain is the graceful path.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("foreground daemon did not exit within 15s of SIGTERM")
	}
	waitDaemonExitAt(t, root)

	// The drained state must be startable again without human cleanup.
	if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
		t.Fatalf("restart after foreground drain: %v\n%s", err, out)
	}
}

// TestCrashRecoverySoakAfterSigkill soaks the §10 crash contract: a daemon
// killed without any drain leaves socket and PID debris behind, and the next
// start recovers — registry intact, seeds re-verified and re-registered —
// over repeated cycles, not just one lucky restart.
func TestCrashRecoverySoakAfterSigkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGKILL semantics are the unix crash model")
	}
	if testing.Short() {
		t.Skip("crash soak needs the real binary")
	}
	bin := buildGot(t)
	root := stateDirForTest(t)
	waitDaemonExitAt(t, root)

	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publishDataDir(gitDir)
	ingestArtifact(t, dataDir, "soak.pack", 8192)

	const cycles = 3
	for cycle := 1; cycle <= cycles; cycle++ {
		if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
			t.Fatalf("cycle %d: daemon start: %v\n%s", cycle, err, out)
		}
		c := dialForTest(t, root)
		if cycle == 1 {
			mustAddRepository(t, c, gitDir)
		}
		awaitTorrents(t, c, 1)
		st, err := c.Status(context.Background())
		if err != nil {
			t.Fatalf("cycle %d: status: %v", cycle, err)
		}
		_ = c.Close()
		if st.Registry.Repositories != 1 {
			t.Fatalf("cycle %d: registry shows %d repositories, want 1", cycle, st.Registry.Repositories)
		}

		// The crash: no stop, no drain, SIGKILL to the detached process.
		pid, err := ReadPID(root)
		if err != nil {
			t.Fatalf("cycle %d: ReadPID before crash: %v", cycle, err)
		}
		killPID(t, pid)
		waitProcessGone(t, pid)
		assertCrashDebrisPresent(t, root)

		// The restart must recover everything without human cleanup.
		if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
			t.Fatalf("cycle %d: restart after crash: %v\n%s", cycle, err, out)
		}
		c2 := dialForTest(t, root)
		awaitTorrents(t, c2, 1)
		_ = c2.Close()
	}

	// Cleanup runs the graceful drain over the recovered state.
	stopDaemon(t, bin, root)
}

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

// assertCrashDebrisPresent proves the crash was real: the debris a crash
// leaves behind is exactly what the next start must clean up.
func assertCrashDebrisPresent(t *testing.T, root string) {
	t.Helper()
	l := NewLayout(root)
	if _, err := os.Stat(l.PID); err != nil {
		t.Fatalf("crash left no PID debris: %v", err)
	}
}

// TestServeStartupFailsCleanWhenStateUnwritable is the disk-full proxy: a
// state root that cannot be written fails startup with its underlying cause,
// leaving no half-written config or PID file (§10: recovery rejects partial
// staging; a failed start never claims a daemon it could not persist).
func TestServeStartupFailsCleanWhenStateUnwritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory enforcement is the unix write-failure model")
	}
	if testing.Short() {
		t.Skip("startup failure needs a live serve")
	}
	root := stateDirForTest(t)
	// PrepareState already created the layout; make every subsequent write
	// fail the way an ENOSPC write does: the directory refuses them.
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatalf("chmod read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), root) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Serve on a read-only state root succeeded; want a named failure")
		}
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) && !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Serve error %v does not name the write failure", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Serve on a read-only state root neither failed nor became ready within 20s")
	}
	// No daemon was persisted, so no PID debris may claim otherwise.
	if _, err := ReadPID(root); err == nil {
		t.Fatal("failed startup left a PID file behind")
	}
}

// TestLowFileDescriptorStartupRecovers proves the daemon starts and serves
// under a constrained fd budget (M25.1 low file-descriptor failure) and that
// the budget is restored afterwards.
func TestLowFileDescriptorStartupRecovers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("RLIMIT_NOFILE is a unix resource")
	}
	if testing.Short() {
		t.Skip("fd-budget serve needs a live serve")
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Skipf("Getrlimit unsupported: %v", err)
	}
	original := limit.Cur
	const budget = 64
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
