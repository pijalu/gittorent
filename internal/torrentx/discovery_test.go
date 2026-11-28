// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"context"
	"testing"
)

// TestReofferWhileStarved pins the retry condition. It is the difference between a consumer
// that queues behind a seeder's peer cap and one that waits forever: retrying a complete
// torrent would keep dialling, and retrying a torrent that already has a peer would fight
// the client's own scheduling.
func TestReofferWhileStarved(t *testing.T) {
	cases := []struct {
		name        string
		complete    bool
		activePeers int
		want        bool
	}{
		{"starved and incomplete retries", false, 0, true},
		{"connected does not retry", false, 1, false},
		{"complete does not retry", true, 0, false},
		{"complete with peers does not retry", true, 2, false},
	}
	for _, tc := range cases {
		if got := reofferWhileStarved(tc.complete, tc.activePeers); got != tc.want {
			t.Fatalf("%s: reofferWhileStarved(%v, %d) = %v, want %v",
				tc.name, tc.complete, tc.activePeers, got, tc.want)
		}
	}
}

// TestDiscoveryWithoutHintsOrDiscoveryDoesNothing keeps the loop from existing at all when
// there is nothing it could add: a goroutine and a 700 ms ticker per transfer is a cost that
// has to buy something. The loop's own lifecycle — starting, re-offering, and stopping on
// cancellation — is covered by every end-to-end transfer and by the swarm test, which fails
// if a starved consumer is never retried.
func TestDiscoveryWithoutHintsOrDiscoveryDoesNothing(t *testing.T) {
	d := startDiscovery(context.Background(), nil, FetchSpec{}, nil)
	select {
	case <-d.done:
	default:
		t.Fatal("a discovery loop started with no hints and no discovery function")
	}
	d.stop()
}
