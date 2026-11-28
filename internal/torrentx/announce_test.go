// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// newTestPeer opens a peer on loopback so the announcement logic can be exercised
// without depending on the network around the machine.
func newTestPeer(t *testing.T, listenAddr string) *Peer {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "peer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create peer directory: %v", err)
	}
	peer, err := OpenPeer(PeerConfig{DataDir: dir, ListenAddr: listenAddr})
	if err != nil {
		t.Fatalf("OpenPeer: %v", err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

// TestDialableHost checks the rule the announcement leans on: a wildcard bind names
// no machine, so it contributes nothing; anything else is reported as given.
func TestDialableHost(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"   ":             "",
		"0.0.0.0":         "",
		"::":              "",
		"[::]":            "",
		"127.0.0.1":       "127.0.0.1",
		"::1":             "::1",
		"192.168.0.137":   "192.168.0.137",
		"seed.example.co": "seed.example.co",
	}
	for in, want := range cases {
		if got := dialableHost(in); got != want {
			t.Errorf("dialableHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAnnounceAddrsUsesTheExplicitHost pins the first rule: when the operator bound
// a specific host, that is the address another machine was told to dial, unchanged.
func TestAnnounceAddrsUsesTheExplicitHost(t *testing.T) {
	peer := newTestPeer(t, "127.0.0.1:0")
	port, err := peer.Port()
	if err != nil {
		t.Fatalf("Port: %v", err)
	}
	addrs := peer.announceAddrs("192.168.0.137")
	if want := net.JoinHostPort("192.168.0.137", strconv.Itoa(port)); len(addrs) != 1 || addrs[0] != want {
		t.Fatalf("announceAddrs(explicit host) = %v, want [192.168.0.137:%d]", addrs, port)
	}
}

// TestAnnounceAddrsNeverAdvertisesAWildcard covers the case that motivated the
// change: with no explicit host, an announcement must never carry 0.0.0.0 or a
// loopback address, because the first names no machine and the second names only
// this one. Whatever is returned has to be dialable and carry the real port.
func TestAnnounceAddrsNeverAdvertisesAWildcard(t *testing.T) {
	peer := newTestPeer(t, "127.0.0.1:0")
	port, err := peer.Port()
	if err != nil {
		t.Fatalf("Port: %v", err)
	}
	// A host with no route out legitimately yields no address at all, so the
	// assertions are conditional on something being announced.
	for _, addr := range peer.announceAddrs("") {
		if want := net.JoinHostPort("", strconv.Itoa(port)); addr == want {
			t.Fatalf("announced %q, which no peer can dial", addr)
		}
		if _, err := PeerAddr(addr); err != nil {
			t.Fatalf("announced an address another machine cannot dial: %v", err)
		}
		host, portText, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("split %q: %v", addr, err)
		}
		gotPort, err := strconv.Atoi(portText)
		if err != nil {
			t.Fatalf("parse port of %q: %v", addr, err)
		}
		if host == "127.0.0.1" || host == "::1" || host == "0.0.0.0" || host == "::" {
			t.Fatalf("announced %q, which is not reachable from another machine", addr)
		}
		if gotPort != port {
			t.Fatalf("announced port %d, but the socket listens on %d", gotPort, port)
		}
	}
}

// TestAnnounceAddrsIsStable proves the announcement does not change between calls:
// the UPnP lookup runs once, so a publication's advertised address cannot drift
// mid-run.
func TestAnnounceAddrsIsStable(t *testing.T) {
	peer := newTestPeer(t, "127.0.0.1:0")
	first := peer.announceAddrs("")
	second := peer.announceAddrs("")
	if len(first) != len(second) {
		t.Fatalf("announcement changed between calls: %v then %v", first, second)
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("announcement changed between calls: %v then %v", first, second)
		}
	}
}

// TestListenHostOf checks that only an explicit host is echoed into a publication;
// a wildcard bind, which is the default, is reported as "no host given".
func TestListenHostOf(t *testing.T) {
	cases := map[string]string{
		"":                "",
		":0":              "",
		":6881":           "",
		"0.0.0.0:6881":    "",
		"[::]:6881":       "",
		"127.0.0.1:0":     "127.0.0.1",
		"192.168.0.137:0": "192.168.0.137",
		"seed.example:1":  "seed.example",
	}
	for in, want := range cases {
		if got := listenHostOf(in); got != want {
			t.Errorf("listenHostOf(%q) = %q, want %q", in, got, want)
		}
	}
}
