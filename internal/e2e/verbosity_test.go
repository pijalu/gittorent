// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const daemonLogTestPassword = "never-log-this-password"

func TestE2EVerbosityLevelsAndDaemonLifecycle(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "daemon-state")
	env := envWith(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+state,
		"GOT_DAEMON_PASSWORD="+daemonLogTestPassword,
		"GOT_DHT=off", "GOT_NO_TRACKER=1", "GOT_VERBOSE=0", "GOT_DEBUG=",
		"HOME="+filepath.Join(root, "home"), "LC_ALL=C",
	)
	t.Cleanup(func() { _, _ = runGot(t, env, "daemon", "stop") })
	quiet := requireQuietDaemonStart(t, env)
	started, startup := requireDebugDaemonStart(t, env, state)
	info, trace := requireInfoAndTraceStatus(t, env)
	assertDaemonLogsHidePassword(t, quiet, started, startup, info, trace)
}

func requireQuietDaemonStart(t *testing.T, env []string) string {
	t.Helper()
	quiet := requireDaemonCommand(t, env, "daemon", "start")
	if strings.Contains(quiet, "INFO got:") || strings.Contains(quiet, "DEBUG got:") {
		t.Fatalf("default start emitted verbose logs:\n%s", quiet)
	}
	requireDaemonCommand(t, env, "daemon", "stop")
	return quiet
}

func requireDebugDaemonStart(t *testing.T, env []string, state string) (string, string) {
	t.Helper()
	started := requireDaemonCommand(t, env, "-vv", "daemon", "start")
	for _, want := range []string{
		"INFO got: connecting to local daemon",
		"INFO got: starting detached daemon",
		"DEBUG got: daemon start probe",
		"DEBUG got: daemon child started",
	} {
		if !strings.Contains(started, want) {
			t.Errorf("debug start lacks %q:\n%s", want, started)
		}
	}
	data, err := os.ReadFile(filepath.Join(state, "daemon-startup.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "INFO got: daemon serving") {
		t.Fatalf("detached child did not inherit verbosity:\n%s", data)
	}
	return started, string(data)
}

func requireInfoAndTraceStatus(t *testing.T, env []string) (string, string) {
	t.Helper()
	info := requireDaemonCommand(t, env, "daemon", "status", "-v")
	if !strings.Contains(info, "INFO got: connecting to local daemon") || strings.Contains(info, "DEBUG got:") {
		t.Fatalf("-v did not select info-only diagnostics:\n%s", info)
	}
	trace := requireDaemonCommand(t, env, "-vvv", "daemon", "status")
	for _, want := range []string{"INFO got:", "DEBUG got: local daemon endpoint", "TRACE got: local daemon RPC client ready"} {
		if !strings.Contains(trace, want) {
			t.Errorf("-vvv lacks %q:\n%s", want, trace)
		}
	}
	return info, trace
}

func requireDaemonCommand(t *testing.T, env []string, args ...string) string {
	t.Helper()
	out, err := runGot(t, env, args...)
	if err != nil {
		t.Fatalf("got %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func assertDaemonLogsHidePassword(t *testing.T, outputs ...string) {
	t.Helper()
	for _, output := range outputs {
		if strings.Contains(output, daemonLogTestPassword) {
			t.Fatalf("daemon diagnostics exposed a password:\n%s", output)
		}
	}
}
