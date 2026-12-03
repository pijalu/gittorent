// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// The registration-hook tests run the real got binary: auto-start, reuse, and
// the --no-daemon bypass are process-level behavior (plan/daemon.md §3, §8).

// TestCLIInitAutoStartsAndRegisters proves init's registration-only hook: the
// command auto-starts the daemon in auto mode, registers the publisher
// repository, and exits — the daemon stays behind to serve it.
func TestCLIInitAutoStartsAndRegisters(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	repoDir := filepath.Join(root, "project")

	out, err := runGot(t, bin, root, "init", "--repo", repoDir, "--bare")
	if err != nil {
		t.Fatalf("got init: %v\n%s", err, out)
	}
	if !strings.Contains(out, "repository got1") {
		t.Fatalf("got init output %q, want the repository ID", out)
	}
	// The daemon the init command started is still there and serves the
	// registered repository.
	if out, err = runGot(t, bin, root, "daemon", "repo", "list"); err != nil ||
		!strings.Contains(out, "publisher") {
		t.Fatalf("repo list after init: %v\n%s", err, out)
	}
	// Registration is init-only: an ordinary Git repository is not signed or
	// published merely because it is registered, so nothing is seeded yet.
	if out, err = runGot(t, bin, root, "daemon", "statistics"); err != nil ||
		!strings.Contains(out, "torrents 0") {
		t.Fatalf("statistics after init: %v\n%s — init must not publish", err, out)
	}
	if out, err := runGot(t, bin, root, "daemon", "stop"); err != nil {
		t.Fatalf("daemon stop: %v\n%s", err, out)
	}
	waitDaemonExitAt(t, root)
}

// TestCLINoDaemonInitNeverStartsDaemon proves the bypass: --no-daemon (and
// GOT_NO_DAEMON=1) runs registration-free and must not start, contact, or
// leave behind a daemon.
func TestCLINoDaemonInitNeverStartsDaemon(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	repoDir := filepath.Join(root, "project")

	out, err := runGotEnv(t, bin, root, map[string]string{"GOT_NO_DAEMON": "1"},
		"init", "--repo", repoDir, "--bare")
	if err != nil {
		t.Fatalf("got init --no-daemon: %v\n%s", err, out)
	}
	out, err = runGot(t, bin, root, "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status: %v\n%s", err, out)
	}
	if !strings.Contains(out, "not running") {
		t.Fatalf("daemon status after no-daemon init: %q, want not running", out)
	}
}

// TestCLIEnsureLocalReusesRunningDaemon proves start is idempotent at the
// process level: an init on a machine whose daemon already serves another
// repository reuses it — one daemon per user, never a second process.
func TestCLIEnsureLocalReusesRunningDaemon(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	t.Setenv(EnvStateDir, root)
	first := publisherFixture(t, root, "first", "demo")
	if _, err := runGot(t, bin, root, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v", err)
	}
	// One stop-and-wait cleanup: the drain must finish before TempDir removal.
	stopDaemonFunc(t, root, func() {
		if out, err := runGot(t, bin, root, "daemon", "stop"); err != nil {
			t.Errorf("daemon stop: %v\n%s", err, out)
		}
	})
	if out, err := runGot(t, bin, root, "daemon", "repo", "add", first); err != nil {
		t.Fatalf("repo add: %v\n%s", err, out)
	}

	// A second repository registers into the same daemon.
	second := publisherFixture(t, root, "second", "other")
	if err := RegisterAfterCommand(second, warnf(t)); err != nil {
		t.Fatalf("RegisterAfterCommand on a running daemon: %v", err)
	}
	out, err := runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list: %v\n%s", err, out)
	}
	if strings.Count(out, "publisher") != 2 {
		t.Fatalf("repo list %q, want two publisher records", out)
	}
	// And it is still the one process the first start made.
	out, err = runGot(t, bin, root, "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status: %v\n%s", err, out)
	}
	if !strings.Contains(out, "daemon running") {
		t.Fatalf("daemon status %q, want one running daemon", out)
	}
}

// TestRegisterAfterCommandHonorsNoDaemon is the in-process proof that the
// hook is a no-op under the bypass: no daemon is contacted and none starts.
func TestRegisterAfterCommandHonorsNoDaemon(t *testing.T) {
	t.Setenv(EnvNoDaemon, "1")
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	if err := RegisterAfterCommand(gitDir, func(string) {}); err != nil {
		t.Fatalf("RegisterAfterCommand under --no-daemon: %v", err)
	}
	if _, err := ReadPID(root); err == nil {
		t.Fatal("a daemon state was created under --no-daemon")
	}
	_ = publish.DataDir(state.PublisherDir(gitDir))
}

// warnf returns a warn function that fails the test when it fires: these
// hooks must succeed quietly.
func warnf(t *testing.T) func(string) {
	return func(msg string) { t.Errorf("unexpected registration warning: %s", msg) }
}
