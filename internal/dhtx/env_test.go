// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"net"
	"testing"
)

// TestDiscoveryDefaultsBindEveryInterface pins the difference between the two
// constructors: the library default is a loopback node that tests can rely on, and
// the command-line settings bind every interface. A node bound to loopback sends its
// queries from a loopback source address, so the public routers answer none of them
// and discovery would look enabled while finding nobody.
func TestDiscoveryDefaultsBindEveryInterface(t *testing.T) {
	cfg, err := Options{}.Config()
	if err != nil {
		t.Fatalf("Options.Config: %v", err)
	}
	if cfg.ListenAddr != PublicListenAddr {
		t.Fatalf("default discovery listen address is %q, want %q", cfg.ListenAddr, PublicListenAddr)
	}
	if host, _, err := net.SplitHostPort(cfg.ListenAddr); err != nil || host != "" {
		t.Fatalf("default discovery listen address %q does not bind every interface", cfg.ListenAddr)
	}

	// The environment path is the one `git-remote-got` and `got clone` take.
	t.Setenv(EnvDHT, "on")
	t.Setenv(EnvListen, "")
	fromEnv, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if fromEnv.ListenAddr != PublicListenAddr {
		t.Fatalf("environment discovery listen address is %q, want %q",
			fromEnv.ListenAddr, PublicListenAddr)
	}
}

// TestDiscoveryHonoursAnExplicitListenAddress proves the default does not override a
// user who names an address, including a loopback one on a private DHT.
func TestDiscoveryHonoursAnExplicitListenAddress(t *testing.T) {
	for _, want := range []string{":6881", "127.0.0.1:0", "[::1]:0"} {
		cfg, err := Options{ListenAddr: want}.Config()
		if err != nil {
			t.Fatalf("Options.Config: %v", err)
		}
		if cfg.ListenAddr != want {
			t.Fatalf("explicit listen address %q became %q", want, cfg.ListenAddr)
		}
	}
	t.Setenv(EnvDHT, "on")
	t.Setenv(EnvListen, "127.0.0.1:6881")
	fromEnv, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if fromEnv.ListenAddr != "127.0.0.1:6881" {
		t.Fatalf("GOT_DHT_LISTEN was ignored: %q", fromEnv.ListenAddr)
	}
}
