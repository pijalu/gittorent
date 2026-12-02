// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestResolveDefaults(t *testing.T) {
	t.Setenv("GOT_DAEMON", "")
	t.Setenv("GOT_DAEMON_ENDPOINT", "")
	t.Setenv("GOT_NO_DAEMON", "")
	s, err := Resolve(Options{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Mode != PolicyAuto {
		t.Fatalf("Mode = %q, want auto", s.Mode)
	}
	if s.Endpoint != "" {
		t.Fatalf("Endpoint = %q, want empty (local IPC)", s.Endpoint)
	}
	if s.NoDaemon {
		t.Fatal("NoDaemon = true, want false")
	}
	if s.StateDir == "" {
		t.Fatal("StateDir empty; want platform per-user default")
	}
}

func TestResolvePrecedenceFlagOverEnv(t *testing.T) {
	t.Setenv("GOT_DAEMON_STATE_DIR", "/env/state")
	t.Setenv("GOT_DAEMON", "off")
	s, err := Resolve(Options{StateDir: "/flag/state", Mode: PolicyAuto})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.StateDir != "/flag/state" {
		t.Fatalf("StateDir = %q, want flag to win over env", s.StateDir)
	}
	if s.Mode != PolicyAuto {
		t.Fatalf("Mode = %q, want flag to win over env", s.Mode)
	}
}

func TestResolveEnvFallback(t *testing.T) {
	t.Setenv("GOT_DAEMON", "off")
	t.Setenv("GOT_NO_DAEMON", "1")
	s, err := Resolve(Options{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Mode != PolicyOff {
		t.Fatalf("Mode = %q, want off from GOT_DAEMON", s.Mode)
	}
	if !s.NoDaemon {
		t.Fatal("NoDaemon = false, want true from GOT_NO_DAEMON=1")
	}
}

func TestResolveRejectsNoDaemonWithRemoteEndpoint(t *testing.T) {
	t.Setenv("GOT_DAEMON_ENDPOINT", "example.com:7073")
	t.Setenv("GOT_NO_DAEMON", "1")
	_, err := Resolve(Options{})
	if !errors.Is(err, ErrRemoteNoDaemon) {
		t.Fatalf("err = %v, want ErrRemoteNoDaemon", err)
	}
}

func TestResolveRejectsBadPolicy(t *testing.T) {
	t.Setenv("GOT_DAEMON", "sometimes")
	if _, err := Resolve(Options{}); !errors.Is(err, ErrBadPolicy) {
		t.Fatalf("err = %v, want ErrBadPolicy", err)
	}
}

func TestResolveRejectsBadEndpoint(t *testing.T) {
	t.Setenv("GOT_DAEMON_ENDPOINT", "no-port-here")
	if _, err := Resolve(Options{}); !errors.Is(err, ErrBadEndpoint) {
		t.Fatalf("err = %v, want ErrBadEndpoint", err)
	}
	t.Setenv("GOT_DAEMON_ENDPOINT", "host:0")
	if _, err := Resolve(Options{}); !errors.Is(err, ErrBadEndpoint) {
		t.Fatalf("err = %v, want ErrBadEndpoint for port 0", err)
	}
}

func TestEndpointIsRemote(t *testing.T) {
	if (Settings{Endpoint: ""}).IsRemote() {
		t.Fatal("empty endpoint must be local")
	}
	if !(Settings{Endpoint: "example.com:7073"}).IsRemote() {
		t.Fatal("host:port endpoint must be remote")
	}
}

func TestResolveStateDirFromEnv(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("GOT_DAEMON_STATE_DIR", dir)
	s, err := Resolve(Options{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.StateDir != dir {
		t.Fatalf("StateDir = %q, want %q", s.StateDir, dir)
	}
}

// TestResolveExplicitPolicyBeatsNoDaemonEnv pins the precedence an explicit
// --daemon flag has over an exported GOT_NO_DAEMON=1 (plan/daemon.md §7):
// the flag channel exists precisely so an operator can outrank the
// environment a Git helper inherited.
func TestResolveExplicitPolicyBeatsNoDaemonEnv(t *testing.T) {
	t.Setenv("GOT_NO_DAEMON", "1")
	s, err := Resolve(Options{Mode: PolicyLocal})
	if err != nil {
		t.Fatalf("Resolve(local under GOT_NO_DAEMON=1): %v", err)
	}
	if s.NoDaemon || !s.UseDaemon {
		t.Fatalf("NoDaemon=%t UseDaemon=%t, want the explicit --daemon flag to outrank the env bypass", s.NoDaemon, s.UseDaemon)
	}
}

// TestResolveNoDaemonFlagBeatsDaemonEnv is the mirror image: an explicit
// --no-daemon outranks an exported policy, including a remote one without an
// endpoint that would otherwise be a configuration error.
func TestResolveNoDaemonFlagBeatsDaemonEnv(t *testing.T) {
	t.Setenv("GOT_DAEMON", "remote")
	s, err := Resolve(Options{NoDaemon: true})
	if err != nil {
		t.Fatalf("Resolve(--no-daemon under GOT_DAEMON=remote): %v", err)
	}
	if !s.NoDaemon || s.UseDaemon {
		t.Fatalf("NoDaemon=%t UseDaemon=%t, want the explicit bypass to win", s.NoDaemon, s.UseDaemon)
	}
	if s.Mode != PolicyAuto {
		t.Fatalf("Mode = %q, want the exported remote policy dropped for a direct run", s.Mode)
	}
}

// TestResolveNoDaemonFlagStillRejectsRemoteEndpoint keeps the one combination
// the plan forbids forbidden even when both sides are explicit flags.
func TestResolveNoDaemonFlagStillRejectsRemoteEndpoint(t *testing.T) {
	t.Setenv("GOT_DAEMON", "")
	if _, err := Resolve(Options{NoDaemon: true, Endpoint: "example.com:7073"}); !errors.Is(err, ErrRemoteNoDaemon) {
		t.Fatalf("err = %v, want ErrRemoteNoDaemon", err)
	}
}
