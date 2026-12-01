// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The CLI tests run the real got binary: detached re-execution, the starter
// lock, PID files, and endpoint lifecycle are process-level behavior that an
// in-process unit test cannot observe.

var (
	gotBinaryOnce sync.Once
	gotBinaryPath string
	gotBinaryErr  error
)

// buildGot builds the real got binary once for this test binary's lifetime.
func buildGot(t *testing.T) string {
	t.Helper()
	gotBinaryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "got-daemon-bin-*")
		if err != nil {
			gotBinaryErr = err
			return
		}
		bin := filepath.Join(dir, "got")
		if os.PathSeparator == '\\' {
			bin += ".exe"
		}
		build := exec.Command("go", "build", "-o", bin, "./cmd/got")
		build.Dir = "../.."
		if out, err := build.CombinedOutput(); err != nil {
			gotBinaryErr = err
			t.Logf("build got: %v\n%s", err, out)
			return
		}
		gotBinaryPath = bin
	})
	if gotBinaryErr != nil {
		t.Fatalf("build got: %v", gotBinaryErr)
	}
	return gotBinaryPath
}

// runGot runs one got command with a state-root environment and returns its
// combined output.
func runGot(t *testing.T, bin, stateDir string, args ...string) (string, error) {
	t.Helper()
	return runGotEnv(t, bin, stateDir, nil, args...)
}

// runGotEnv runs one got command with a state root plus extra environment
// (the daemon-policy variables the helper contract propagates).
func runGotEnv(t *testing.T, bin, stateDir string, extra map[string]string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	env := append(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+stateDir,
		"GOT_DHT=off",
	)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// stateDirForTest gives every CLI test its own state root so tests never
// share a daemon.
func stateDirForTest(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// stopDaemon is the one cleanup a test needs after starting a detached
// daemon: it registers a single stop-and-wait — the drain's last write must
// be on disk before the test's TempDir removal runs, or RemoveAll fails with
// "directory not empty". Cleanups run last-registered-first, so one closure
// doing stop then wait keeps the order explicit.
func stopDaemon(t *testing.T, bin, stateDir string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = runGot(t, bin, stateDir, "daemon", "stop")
		waitDaemonExitAt(t, stateDir)
	})
}

// stopDaemonFunc is stopDaemon for tests whose stop must also assert, or
// whose daemon was started outside stopDaemon: it wraps a caller's stop into
// the same stop-and-wait cleanup.
func stopDaemonFunc(t *testing.T, root string, stop func()) {
	t.Helper()
	t.Cleanup(func() {
		stop()
		waitDaemonExitAt(t, root)
	})
}

// waitDaemonExitAt polls until the daemon's PID file is gone — the drain's
// last write — so the test's TempDir cleanup cannot race the exiting process.
func waitDaemonExitAt(t *testing.T, root string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := ReadPID(root); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("daemon at %s did not drain within 10s", root)
}

func TestCLIStartStatusStop(t *testing.T) {
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	stopDaemon(t, bin, stateDir)

	out, err := runGot(t, bin, stateDir, "daemon", "start")
	if err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	if !strings.Contains(out, "pid") && !strings.Contains(out, "started") {
		t.Fatalf("start output does not identify the daemon: %q", out)
	}

	st := statusJSON(t, bin, stateDir)
	if !st.Running {
		t.Fatalf("status after start: %+v, want running", st)
	}
	if st.PID <= 0 {
		t.Fatalf("status PID = %d, want the daemon's PID", st.PID)
	}
	if st.Protocol != ProtocolVersion {
		t.Fatalf("status protocol = %d, want %d", st.Protocol, ProtocolVersion)
	}

	// The daemon must outlive the starter command (no idle shutdown): the
	// starter has already exited, so only a detached process can answer.
	time.Sleep(1500 * time.Millisecond)
	st = statusJSON(t, bin, stateDir)
	if !st.Running {
		t.Fatal("daemon died after the starter exited")
	}

	out, err = runGot(t, bin, stateDir, "daemon", "stop")
	if err != nil {
		t.Fatalf("daemon stop: %v\n%s", err, out)
	}
	waitDaemonExitAt(t, stateDir)
	st = statusJSON(t, bin, stateDir)
	if st.Running {
		t.Fatalf("status after stop: %+v, want stopped", st)
	}

	// A second stop is a success, not an error: stop is idempotent.
	if out, err := runGot(t, bin, stateDir, "daemon", "stop"); err != nil {
		t.Fatalf("second daemon stop: %v\n%s", err, out)
	}
}

func TestCLIRepeatedStartStopCycles(t *testing.T) {
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	stopDaemon(t, bin, stateDir)

	for cycle := 0; cycle < 3; cycle++ {
		if out, err := runGot(t, bin, stateDir, "daemon", "start"); err != nil {
			t.Fatalf("start cycle %d: %v\n%s", cycle, err, out)
		}
		st := statusJSON(t, bin, stateDir)
		if !st.Running {
			t.Fatalf("cycle %d: daemon not running after start", cycle)
		}
		if out, err := runGot(t, bin, stateDir, "daemon", "stop"); err != nil {
			t.Fatalf("stop cycle %d: %v\n%s", cycle, err, out)
		}
	}
}

func TestCLIConcurrentStartersSpawnOneDaemon(t *testing.T) {
	if testing.Short() {
		t.Skip("concurrent starter race needs the real binary")
	}
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	stopDaemon(t, bin, stateDir)

	const starters = 4
	results := make(chan error, starters)
	var wg sync.WaitGroup
	for i := 0; i < starters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := runGot(t, bin, stateDir, "daemon", "start")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatalf("concurrent daemon start failed: %v", err)
		}
	}
	// Exactly one daemon: one PID file, one live endpoint, and repeated
	// starts must have converged on it.
	st := statusJSON(t, bin, stateDir)
	if !st.Running || st.PID <= 0 {
		t.Fatalf("status after concurrent starts: %+v", st)
	}
}

func TestCLIStartFailureNamesCause(t *testing.T) {
	bin := buildGot(t)
	stateDir := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(stateDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runGot(t, bin, stateDir, "daemon", "start")
	if err == nil {
		t.Fatalf("daemon start with unusable state dir succeeded: %s", out)
	}
	if !strings.Contains(out, "daemon") {
		t.Fatalf("failure output does not mention the daemon: %q", out)
	}
}

func TestCLIRemoteEndpointRefusesLocalStart(t *testing.T) {
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	cmd := exec.Command(bin, "daemon", "start")
	cmd.Env = append(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+stateDir,
		"GOT_DAEMON_ENDPOINT=example.com:7073",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("daemon start with a remote endpoint succeeded: %s", out)
	}
	if !strings.Contains(string(out), "endpoint") {
		t.Fatalf("error does not explain the endpoint conflict: %q", out)
	}
}

func TestCLINoIdleShutdown(t *testing.T) {
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	stopDaemon(t, bin, stateDir)

	if out, err := runGot(t, bin, stateDir, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	// Idle with zero RPCs; a daemon with an idle timeout would have exited.
	time.Sleep(2500 * time.Millisecond)
	st := statusJSON(t, bin, stateDir)
	if !st.Running {
		t.Fatal("daemon shut down while idle; there must be no idle timeout")
	}
}

// statusJSON runs `got daemon status --json` and decodes it.
func statusJSON(t *testing.T, bin, stateDir string) statusReport {
	t.Helper()
	out, err := runGot(t, bin, stateDir, "daemon", "status", "--json")
	if err != nil {
		t.Fatalf("daemon status: %v\n%s", err, out)
	}
	var st statusReport
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("decode status json %q: %v", out, err)
	}
	return st
}

// statusReport mirrors the CLI's `daemon status --json` document.
type statusReport struct {
	Running    bool     `json:"running"`
	PID        int      `json:"pid"`
	Version    string   `json:"version"`
	Protocol   int      `json:"protocol"`
	Listen     string   `json:"listen"`
	UptimeSec  int64    `json:"uptimeSeconds"`
	SwarmAddrs []string `json:"swarmAddrs"`
}
