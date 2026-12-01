// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run the real got binary to prove the flag-level daemon policy
// surface (plan/daemon.md §8, M23.2): flags must decide per invocation,
// outrank the environment, keep a running daemon untouched under the bypass,
// never fork a local daemon for a remote endpoint, and warn loudly instead of
// silently skipping when auto-start fails.

// TestCLINoDaemonFlagBypassesRunningDaemon proves --no-daemon is a real
// bypass and not decoration: the same init that registers when the flag is
// absent leaves a running daemon with exactly its previous records.
func TestCLINoDaemonFlagBypassesRunningDaemon(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	stopDaemon(t, bin, root)
	first := publisherFixture(t, root, "first", "demo")
	if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	if out, err := runGot(t, bin, root, "daemon", "repo", "add", first); err != nil {
		t.Fatalf("repo add: %v\n%s", err, out)
	}

	// The bypass: init succeeds directly, and the running daemon neither
	// gains the repository nor goes away.
	out, err := runGotEnv(t, bin, root, map[string]string{"GOT_DAEMON": "auto"},
		"init", "--repo", filepath.Join(root, "bypass"), "--bare", "--no-daemon")
	if err != nil {
		t.Fatalf("init --no-daemon: %v\n%s", err, out)
	}
	out, err = runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list after --no-daemon init: %v\n%s", err, out)
	}
	if got := strings.Count(out, "publisher"); got != 1 {
		t.Fatalf("repo list after --no-daemon init: %q, want only the pre-existing record", out)
	}

	// Positive control: the same command without the flag registers.
	if out, err := runGot(t, bin, root, "init", "--repo", filepath.Join(root, "control"), "--bare"); err != nil {
		t.Fatalf("init without the flag: %v\n%s", err, out)
	}
	out, err = runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list after plain init: %v\n%s", err, out)
	}
	if got := strings.Count(out, "publisher"); got != 2 {
		t.Fatalf("repo list after plain init: %q, want the new record registered too", out)
	}
}

// TestCLIDaemonFlagOverridesNoDaemonEnv pins the precedence the flags exist
// for: an explicit --daemon local wins over an exported GOT_NO_DAEMON=1, the
// same way every got flag outranks its environment variable.
func TestCLIDaemonFlagOverridesNoDaemonEnv(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	stopDaemon(t, bin, root)
	if out, err := runGotEnv(t, bin, root, map[string]string{"GOT_NO_DAEMON": "1"},
		"init", "--repo", filepath.Join(root, "project"), "--bare", "--daemon", "local"); err != nil {
		t.Fatalf("init --daemon local under GOT_NO_DAEMON=1: %v\n%s", err, out)
	}
	out, err := runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list: %v\n%s", err, out)
	}
	if !strings.Contains(out, "publisher") {
		t.Fatalf("repo list %q, want the --daemon local flag to have registered", out)
	}
}

// TestCLIDaemonStateDirFlagBeatsEnv proves --daemon-state-dir moves the state
// root even when the environment names another one: the daemon this command
// starts lives under the flag's directory, and the env-rooted daemon space
// stays empty.
func TestCLIDaemonStateDirFlagBeatsEnv(t *testing.T) {
	bin := buildGot(t)
	envRoot := stateDirForTest(t)
	flagRoot := filepath.Join(t.TempDir(), "flagroot")
	repo := filepath.Join(envRoot, "project")

	out, err := runGot(t, bin, envRoot, "init", "--repo", repo, "--bare",
		"--daemon-state-dir", flagRoot)
	if err != nil {
		t.Fatalf("init --daemon-state-dir: %v\n%s", err, out)
	}
	if _, err := ReadPID(flagRoot); err != nil {
		t.Fatalf("no daemon state under the flag root %s: %v\n%s", flagRoot, err, out)
	}
	if _, err := ReadPID(envRoot); err == nil {
		t.Fatalf("daemon state leaked into the env root %s despite the flag", envRoot)
	}
	if out, err := runGot(t, bin, flagRoot, "daemon", "repo", "list"); err != nil ||
		!strings.Contains(out, "publisher") {
		t.Fatalf("repo list under the flag root: %v\n%s", err, out)
	}
	if out, err := runGot(t, bin, flagRoot, "daemon", "stop"); err != nil {
		t.Fatalf("daemon stop: %v\n%s", err, out)
	}
	waitDaemonExitAt(t, flagRoot)
}

// TestCLIRemoteEndpointNeverStartsLocalDaemon proves a remote endpoint is
// remote-state administration: init succeeds directly, and no local daemon is
// forked for it — by flag or by the helper's environment variable.
func TestCLIRemoteEndpointNeverStartsLocalDaemon(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	endpoint := "127.0.0.1:59999"

	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"env", map[string]string{"GOT_DAEMON_ENDPOINT": endpoint},
			[]string{"init", "--repo", filepath.Join(root, "envcase"), "--bare"}},
		{"flag", nil,
			[]string{"init", "--repo", filepath.Join(root, "flagcase"), "--bare",
				"--daemon-endpoint", endpoint}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runGotEnv(t, bin, root, tc.env, tc.args...)
			if err != nil {
				t.Fatalf("init with remote endpoint: %v\n%s", err, out)
			}
			if _, err := ReadPID(root); err == nil {
				t.Fatalf("a local daemon was started for remote endpoint %s", endpoint)
			}
		})
	}

	// The forbidden combination is a usage error, not a silent retarget:
	// bypass and remote endpoint cannot coexist, and the repository the
	// command was pointed at is not created.
	out, err := runGot(t, bin, root, "init", "--repo", filepath.Join(root, "rejected"),
		"--bare", "--no-daemon", "--daemon-endpoint", endpoint)
	if err == nil {
		t.Fatalf("init --no-daemon --daemon-endpoint: succeeded with %q, want a usage error", out)
	}
	if !strings.Contains(out+err.Error(), "cannot be combined") {
		t.Fatalf("error %v (%s), want the remote+bypass remedy", err, out)
	}
	if _, statErr := os.Stat(filepath.Join(root, "rejected")); !os.IsNotExist(statErr) {
		t.Fatalf("init created the repository before rejecting the combination")
	}
}

// TestCLIAutoStartFailureWarnsNotSilent pins the failure contract: when the
// daemon cannot auto-start, the finished operation still succeeds but the
// registration failure is announced with its cause — never swallowed.
func TestCLIAutoStartFailureWarnsNotSilent(t *testing.T) {
	bin := buildGot(t)
	root := t.TempDir()
	// A regular file where the state root belongs: every mkdir/socket/pid
	// operation under it fails, which is exactly what a broken auto-start
	// looks like.
	blocked := filepath.Join(root, "state")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "project")

	out, err := runGot(t, bin, blocked, "init", "--repo", repo, "--bare")
	if err != nil {
		t.Fatalf("init with broken auto-start: %v\n%s", err, out)
	}
	if !strings.Contains(out, "daemon registration after init") {
		t.Fatalf("init output %q, want the loud registration warning", out)
	}
	if !strings.Contains(out, "start daemon for registration") {
		t.Fatalf("init output %q, want the underlying auto-start cause", out)
	}
}
