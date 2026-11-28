// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package swarm keeps a got node a good peer: it decides which addresses a node
// dials and keeps every torrent the node holds advertised (plan.md §9.3, §9.6).
//
// Both halves are policy, not verification. A peer address decides who to ask
// for bytes, and an announcement decides who can ask us; neither may influence
// what is accepted (§9.4). Announcement failures are therefore reported and
// retried, never fatal: a node that cannot announce still publishes, downloads
// and verifies normally (§9.7).
package swarm

import (
	"os"
	"sort"
	"strings"

	"github.com/pijalu/gittorent/internal/torrentx"
)

// DefaultMaxPeers bounds how many addresses one transfer will dial. A DHT lookup
// can return a flooded peer list, and an unbounded dial set turns a hostile
// swarm into a local resource problem; the cap cuts after deduplication and
// sorting, so the same inputs always keep the same peers.
const DefaultMaxPeers = 64

// Normalize merges peer lists from every source into one deterministic set.
//
// Order matters and is not incidental: a source that reports a million
// addresses and a source that reports the two useful ones must not be able to
// reorder each other, so the result is sorted. Each address passes the
// dialability policy (torrentx.PeerAddr), duplicates collapse, and the first
// DefaultMaxPeers survive. Rejected addresses are returned rather than dropped
// silently, so a caller can name them once.
func Normalize(lists ...[]string) (peers, rejected []string) {
	seen := make(map[string]struct{})
	bad := make(map[string]struct{})
	for _, list := range lists {
		for _, addr := range list {
			normalized, err := torrentx.PeerAddr(strings.TrimSpace(addr))
			if err != nil {
				bad[strings.TrimSpace(addr)] = struct{}{}
				continue
			}
			if _, ok := seen[normalized]; ok {
				continue
			}
			seen[normalized] = struct{}{}
			peers = append(peers, normalized)
		}
	}
	for addr := range bad {
		rejected = append(rejected, addr)
	}
	sort.Strings(rejected)
	sort.Strings(peers)
	if len(peers) > DefaultMaxPeers {
		peers = peers[:DefaultMaxPeers]
	}
	return peers, rejected
}

// FilterSelf removes addresses that name this node, so a seeder never dials itself.
//
// The addresses come from the node's own announcement (announceAddrs) and from its listen
// port; candidates arrive from the DHT, from PEX and from x.pe hints, and all three can
// carry our own address back to us. A home router rarely hairpins, so dialling it produces
// sockets stuck in SYN_SENT and retries that only cost time.
func FilterSelf(peers, self []string) (kept, dropped []string) {
	own := make(map[string]struct{}, len(self))
	for _, addr := range self {
		if normalized, err := torrentx.PeerAddr(strings.TrimSpace(addr)); err == nil {
			own[normalized] = struct{}{}
		}
	}
	if len(own) == 0 {
		return peers, nil
	}
	kept = make([]string, 0, len(peers))
	for _, addr := range peers {
		normalized, err := torrentx.PeerAddr(strings.TrimSpace(addr))
		if err != nil {
			// Leave invalid addresses for Normalize to reject and report; this filter only
			// removes the ones that are certainly us.
			kept = append(kept, addr)
			continue
		}
		if _, isSelf := own[normalized]; isSelf {
			dropped = append(dropped, normalized)
			continue
		}
		kept = append(kept, addr)
	}
	sort.Strings(dropped)
	return kept, dropped
}

// EnvPeers names the environment variable that carries explicit peer hints.
// The remote helper is a child process of `git`, so flags for it travel in the
// environment exactly like GOT_DHT_BOOTSTRAP does.
const EnvPeers = "GOT_PEERS"

// FromEnv reads the explicit peer hints an environment requests.
func FromEnv() []string {
	return SplitList(os.Getenv(EnvPeers))
}

// SplitList parses a comma or space separated address list, ignoring blanks.
func SplitList(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
