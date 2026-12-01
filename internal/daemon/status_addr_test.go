// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"net"
	"strings"
	"testing"
)

// TestCLIStatusReportsSwarmAddrs proves a running daemon tells clients where
// its BitTorrent peer listens: without a swarm address in status, a client
// that must hand-craft a peer hint (and an operator sharing one) has nothing
// to point at. The addresses must be dialable-looking host:port pairs.
func TestCLIStatusReportsSwarmAddrs(t *testing.T) {
	bin := buildGot(t)
	stateDir := stateDirForTest(t)
	stopDaemon(t, bin, stateDir)

	if out, err := runGot(t, bin, stateDir, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	st := statusJSON(t, bin, stateDir)
	if !st.Running {
		t.Fatalf("status after start: %+v, want running", st)
	}
	if len(st.SwarmAddrs) == 0 {
		t.Fatalf("status lists no swarm addresses; a peer hint has nothing to point at: %+v", st)
	}
	for _, addr := range st.SwarmAddrs {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("swarm address %q is not host:port", addr)
		}
		if port == "" || net.ParseIP(host) == nil {
			t.Fatalf("swarm address %q has no usable IP and port", addr)
		}
	}
	if out, err := runGot(t, bin, stateDir, "daemon", "status"); err != nil {
		t.Fatalf("daemon status: %v\n%s", err, out)
	} else if !strings.Contains(out, "swarm") {
		t.Fatalf("plain status does not mention the swarm listener: %q", out)
	}
}
