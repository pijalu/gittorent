// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package swarm_test

import (
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/swarm"
)

// TestNormalizeMergesEverySource is the peer-acquisition contract: three sources,
// one deterministic set, duplicates collapsed, order stable regardless of which
// source reported what.
func TestNormalizeMergesEverySource(t *testing.T) {
	fromDHT := []string{"127.0.0.1:7001", "127.0.0.1:7002"}
	fromMagnet := []string{"127.0.0.1:7002", "127.0.0.1:7003"}
	fromPointer := []string{"127.0.0.1:7001"}
	peers, rejected := swarm.Normalize(fromDHT, fromMagnet, fromPointer)
	want := []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"}
	if len(rejected) != 0 {
		t.Fatalf("Normalize rejected %v, want nothing", rejected)
	}
	if strings.Join(peers, ",") != strings.Join(want, ",") {
		t.Fatalf("Normalize = %v, want %v", peers, want)
	}
	// The same inputs in another order must produce the same set and order.
	again, _ := swarm.Normalize(fromPointer, fromDHT, fromMagnet)
	if strings.Join(again, ",") != strings.Join(peers, ",") {
		t.Fatalf("Normalize is order dependent: %v then %v", peers, again)
	}
}

// TestNormalizeRejectsUndialablePeers proves the dialability policy and the "no peer
// address is a silent no-op" rule: what cannot be dialled is reported, not kept. A
// LAN address, a public address and a DNS name are all kept, because reaching another
// machine is the whole point of the swarm.
func TestNormalizeRejectsUndialablePeers(t *testing.T) {
	peers, rejected := swarm.Normalize([]string{
		"0.0.0.0:6881",     // the wildcard names no machine
		"127.0.0.1:0",      // no dialable port
		"127.0.0.1:6881",   // fine
		"127.0.0.1:6881 ",  // whitespace is not a distinct address
		"127.0.0.1:6881/x", // malformed
	})
	if len(peers) != 1 || peers[0] != "127.0.0.1:6881" {
		t.Fatalf("Normalize kept %v, want only 127.0.0.1:6881", peers)
	}
	if len(rejected) != 3 {
		t.Fatalf("Normalize rejected %d addresses (%v), want 3", len(rejected), rejected)
	}
}

// TestNormalizeKeepsReachableHosts proves the other half of the policy: an address
// another machine can dial survives normalization whatever it looks like, since a
// hint only decides who to ask and never what to accept.
func TestNormalizeKeepsReachableHosts(t *testing.T) {
	peers, rejected := swarm.Normalize([]string{
		"192.168.0.137:6881",
		"1.2.3.4:6881",
		"peer.example:6881",
		"[2001:db8::1]:6881",
	})
	if len(rejected) != 0 {
		t.Fatalf("Normalize rejected %v, want nothing", rejected)
	}
	if len(peers) != 4 {
		t.Fatalf("Normalize kept %v, want all four", peers)
	}
}

// TestNormalizeCapsThePeerSet proves a flooded lookup cannot turn into an
// unbounded dial set, and that the survivors are the deterministic first ones.
func TestNormalizeCapsThePeerSet(t *testing.T) {
	flood := make([]string, 0, swarm.DefaultMaxPeers*3)
	for port := 1000; port < 1000+swarm.DefaultMaxPeers*3; port++ {
		flood = append(flood, "127.0.0.1:"+itoa(port))
	}
	peers, rejected := swarm.Normalize(flood)
	if len(peers) != swarm.DefaultMaxPeers {
		t.Fatalf("Normalize kept %d peers, want the cap %d", len(peers), swarm.DefaultMaxPeers)
	}
	if len(rejected) != 0 {
		t.Fatalf("Normalize rejected %d addresses, want none", len(rejected))
	}
	if peers[0] != "127.0.0.1:1000" {
		t.Fatalf("cap kept %v, want the sorted head of the set", peers[:1])
	}
}

// itoa renders a port without pulling strconv into the test's imports.
func itoa(value int) string {
	digits := "0123456789"
	if value == 0 {
		return "0"
	}
	var out []byte
	for value > 0 {
		out = append([]byte{digits[value%10]}, out...)
		value /= 10
	}
	return string(out)
}
