// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package swarm_test

import (
	"testing"

	"github.com/pijalu/gittorent/internal/swarm"
)

// TestFilterSelfDropsOurOwnAnnouncement is the fix for a seeder dialling itself: its own
// announced address comes back through the DHT, through PEX and through a pasted link, and
// a home router does not route it back, so every attempt sits in SYN_SENT.
func TestFilterSelfDropsOurOwnAnnouncement(t *testing.T) {
	self := []string{"192.168.0.137:59470", "81.164.148.85:59470"}
	peers := []string{"192.168.0.137:59470", "192.168.0.137:6881", "81.164.148.85:59470"}
	kept, dropped := swarm.FilterSelf(peers, self)
	if len(kept) != 1 || kept[0] != "192.168.0.137:6881" {
		t.Fatalf("kept %v, want only the foreign port", kept)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped %v, want the two addresses that are this node", dropped)
	}
}

// TestFilterSelfKeepsAStranger proves the filter is not a blanket ban on the LAN: another
// machine's address must survive, or a seeder on a shared network would stop working.
func TestFilterSelfKeepsAStranger(t *testing.T) {
	kept, dropped := swarm.FilterSelf([]string{"192.168.0.42:6881"}, []string{"192.168.0.137:6881"})
	if len(kept) != 1 || len(dropped) != 0 {
		t.Fatalf("kept %v dropped %v, want the stranger kept", kept, dropped)
	}
}

// TestFilterSelfWithoutSelfAddressesChangesNothing proves a node that announces nothing
// behaves exactly as before: there is nothing to compare against.
func TestFilterSelfWithoutSelfAddressesChangesNothing(t *testing.T) {
	peers := []string{"192.168.0.42:6881", "192.168.0.43:6881"}
	kept, dropped := swarm.FilterSelf(peers, nil)
	if len(kept) != len(peers) || len(dropped) != 0 {
		t.Fatalf("kept %v dropped %v, want the list untouched", kept, dropped)
	}
}

// TestFilterSelfLeavesMalformedCandidatesForNormalize proves the two policies stay separate:
// this filter only removes what is certainly us, and Normalize remains the one place that
// rejects an address and reports it.
func TestFilterSelfLeavesMalformedCandidatesForNormalize(t *testing.T) {
	kept, dropped := swarm.FilterSelf([]string{"not-an-address"}, []string{"192.168.0.137:6881"})
	if len(kept) != 1 || len(dropped) != 0 {
		t.Fatalf("kept %v dropped %v, want the malformed entry passed through", kept, dropped)
	}
}
