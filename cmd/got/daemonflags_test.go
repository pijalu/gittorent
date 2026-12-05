// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/got/internal/daemon"
)

// daemonFlagCommands are the commands plan/daemon.md §8 puts under daemon
// policy: every transfer/publication command, registration-only init, and
// daemon-coordinated cache maintenance.
// Each must accept the shared flag set so an operator can select, isolate,
// or bypass the daemon per invocation without touching the environment.
var daemonFlagCommands = []string{"init", "clone", "pull", "publish", "serve", "seed", "cache"}

// clearDaemonEnv isolates these tests from whatever the developer's shell
// exports: the flags under test must decide, not the environment.
func clearDaemonEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{daemon.EnvDaemon, daemon.EnvNoDaemon, daemon.EnvEndpoint, daemon.EnvStateDir} {
		t.Setenv(name, "")
	}
}

// TestDaemonFlagsDocumentedOnEveryTransferCommand keeps `got help COMMAND`
// honest about the daemon surface every policy-bound command carries.
func TestDaemonFlagsDocumentedOnEveryTransferCommand(t *testing.T) {
	clearDaemonEnv(t)
	for _, cmd := range daemonFlagCommands {
		entry, ok := helpTopics[cmd]
		if !ok {
			t.Fatalf("command %q has no help topic", cmd)
		}
		joined := strings.Join(entry.flags, "\n")
		for _, want := range []string{"--daemon ", "--no-daemon", "--daemon-endpoint", "--daemon-state-dir"} {
			if !strings.Contains(joined, want) {
				t.Errorf("got help %s documents flags %q, want %s among them", cmd, joined, want)
			}
		}
	}
}

// TestDaemonFlagsRejectIncompatibleCombinationBeforeWork proves the usage
// error the plan demands: a bypass and a remote endpoint cannot be combined,
// and the command fails on that combination before doing any work at all —
// init must not create the repository it was pointed at.
func TestDaemonFlagsRejectIncompatibleCombinationBeforeWork(t *testing.T) {
	clearDaemonEnv(t)
	root := t.TempDir()
	missing := filepath.Join(root, "never-created")

	cases := []struct {
		name string
		args []string
	}{
		{"init", []string{"init", "--repo", missing, "--bare", "--no-daemon",
			"--daemon-endpoint", "127.0.0.1:6550"}},
		{"clone", []string{"clone", "--pointer", filepath.Join(root, "none.json"),
			filepath.Join(root, "dst"), "--no-daemon", "--daemon-endpoint", "127.0.0.1:6550"}},
		{"pull", []string{"pull", "--repo", missing, "--no-daemon",
			"--daemon-endpoint", "127.0.0.1:6550"}},
		{"publish", []string{"publish", "--repo", missing, "--no-daemon",
			"--daemon-endpoint", "127.0.0.1:6550"}},
		{"serve", []string{"serve", "--repo", missing, "--no-daemon",
			"--daemon-endpoint", "127.0.0.1:6550"}},
		{"seed", []string{"seed", "--no-daemon", "--daemon-endpoint", "127.0.0.1:6550"}},
		{"cache prune", []string{"cache", "prune", "--cache", missing, "--no-daemon",
			"--daemon-endpoint", "127.0.0.1:6550"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := run(tc.args)
			if !errors.Is(err, daemon.ErrRemoteNoDaemon) {
				t.Fatalf("got %s: %v, want the remote+bypass usage error", tc.name, err)
			}
			if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
				t.Errorf("%s created %s before rejecting the flag combination", tc.name, missing)
			}
		})
	}
}

// TestDaemonFlagsRejectBadPolicyAndEndpoint pins the other early validations:
// a policy value or endpoint the resolver refuses fails the command before
// any transfer work starts.
func TestDaemonFlagsRejectBadPolicyAndEndpoint(t *testing.T) {
	clearDaemonEnv(t)
	root := t.TempDir()
	err := run([]string{"init", "--repo", filepath.Join(root, "p"), "--bare",
		"--daemon", "sometimes"})
	if !errors.Is(err, daemon.ErrBadPolicy) {
		t.Fatalf("init --daemon sometimes: %v, want ErrBadPolicy", err)
	}
	err = run([]string{"init", "--repo", filepath.Join(root, "q"), "--bare",
		"--daemon-endpoint", "host-only"})
	if !errors.Is(err, daemon.ErrBadEndpoint) {
		t.Fatalf("init --daemon-endpoint host-only: %v, want ErrBadEndpoint", err)
	}
	err = run([]string{"init", "--repo", filepath.Join(root, "r"), "--bare",
		"--daemon", "remote"})
	if !errors.Is(err, daemon.ErrRemoteNeedsEndpoint) {
		t.Fatalf("init --daemon remote without endpoint: %v, want ErrRemoteNeedsEndpoint", err)
	}
}

// parseDaemonFlags builds the flag set the way every command does and parses
// the given arguments into it, so the tests exercise exactly what a real
// invocation sees.
func parseDaemonFlags(t *testing.T, args ...string) *daemonFlags {
	t.Helper()
	var f daemonFlags
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	f.register(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	return &f
}

// TestHelperEnvCarriesExplicitDaemonFlags pins the git-remote-got contract
// (plan/daemon.md §8): the helper receives GOT_NO_DAEMON and a remote
// endpoint through its environment when the command line names them, and
// inherits untouched when it does not.
func TestHelperEnvCarriesExplicitDaemonFlags(t *testing.T) {
	clearDaemonEnv(t)
	base := []string{"PATH=/bin", "HOME=/home/u"}

	t.Run("unset flags inherit everything", func(t *testing.T) {
		if got := applyDaemonFlagsToEnv(base, &daemonFlags{}); len(got) != len(base) {
			t.Fatalf("applyDaemonFlagsToEnv changed %v with no flags given", got)
		}
	})

	t.Run("no-daemon flag is forwarded", func(t *testing.T) {
		env := applyDaemonFlagsToEnv(base, parseDaemonFlags(t, "--no-daemon"))
		if !hasEnv(env, "GOT_NO_DAEMON=1") {
			t.Fatalf("env %v, want GOT_NO_DAEMON=1 forwarded to the helper", env)
		}
	})

	t.Run("remote endpoint is forwarded verbatim", func(t *testing.T) {
		env := applyDaemonFlagsToEnv(base, parseDaemonFlags(t, "--daemon-endpoint", "daemon.example:7073"))
		if !hasEnv(env, "GOT_DAEMON_ENDPOINT=daemon.example:7073") {
			t.Fatalf("env %v, want the remote endpoint forwarded", env)
		}
	})
}

// TestHelperEnvExplicitPolicyReplacesExported proves a flag outranks the
// shell in the helper child: the exported policy variables are replaced by
// what the command line chose, while credential variables — which have no
// flag by design — survive the replacement.
func TestHelperEnvExplicitPolicyReplacesExported(t *testing.T) {
	clearDaemonEnv(t)
	inherited := []string{
		"PATH=/bin", "HOME=/home/u",
		"GOT_NO_DAEMON=1", "GOT_DAEMON=off", "GOT_DAEMON_ENDPOINT=10.0.0.1:7070",
		"GOT_DAEMON_STATE_DIR=/env/state", "GOT_DAEMON_PASSWORD=keep-me",
	}
	f := parseDaemonFlags(t, "--daemon", "local", "--daemon-state-dir", "/flag/state")
	env := applyDaemonFlagsToEnv(inherited, f)
	for _, gone := range []string{
		"GOT_NO_DAEMON=1", "GOT_DAEMON=off",
		"GOT_DAEMON_ENDPOINT=10.0.0.1:7070", "GOT_DAEMON_STATE_DIR=/env/state",
	} {
		if hasEnv(env, gone) {
			t.Fatalf("env %v, want the exported %s replaced by the flags", env, gone)
		}
	}
	if !hasEnv(env, "GOT_DAEMON=local") || !hasEnv(env, "GOT_DAEMON_STATE_DIR=/flag/state") {
		t.Fatalf("env %v, want the explicit policy forwarded", env)
	}
	if !hasEnv(env, "GOT_DAEMON_PASSWORD=keep-me") {
		t.Fatalf("env %v, want the exported credential preserved", env)
	}
}

func hasEnv(env []string, entry string) bool {
	for _, e := range env {
		if e == entry {
			return true
		}
	}
	return false
}
