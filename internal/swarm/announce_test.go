// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package swarm_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/swarm"
)

// fakeAnnouncer records announcements so a test can assert what a node claims to
// hold, and can be told to fail.
type fakeAnnouncer struct {
	mu     sync.Mutex
	live   map[string]int
	starts int
	stops  int
	fail   error
}

func newFakeAnnouncer() *fakeAnnouncer {
	return &fakeAnnouncer{live: make(map[string]int)}
}

func (f *fakeAnnouncer) Announce(infoHash string, port int) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	f.live[infoHash] = port
	f.starts++
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.live, infoHash)
			f.stops++
		})
	}, nil
}

func (f *fakeAnnouncer) held() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]int, len(f.live))
	for hash, port := range f.live {
		out[hash] = port
	}
	return out
}

// TestAnnouncesHoldsEveryTorrent proves a seeder advertises everything it holds,
// including torrents added later, which is what makes a node that downloaded
// something announce it too (G10 item 1).
func TestAnnouncesHoldsEveryTorrent(t *testing.T) {
	announcer := newFakeAnnouncer()
	announces := swarm.NewAnnounces(announcer, time.Hour, nil)
	announces.Hold([]string{"aaa", "bbb"}, 7001)
	if held := announcer.held(); len(held) != 2 || held["aaa"] != 7001 || held["bbb"] != 7001 {
		t.Fatalf("held = %v, want aaa and bbb on port 7001", held)
	}
	// Holding the same set again must not churn the DHT.
	announces.Hold([]string{"aaa", "bbb"}, 7001)
	if announcer.starts != 2 {
		t.Fatalf("re-holding an unchanged set announced %d times, want 2", announcer.starts)
	}
	// A torrent the node no longer holds is deregistered, a new one is announced.
	announces.Hold([]string{"bbb", "ccc"}, 7001)
	held := announcer.held()
	if len(held) != 2 || held["bbb"] != 7001 || held["ccc"] != 7001 {
		t.Fatalf("held = %v, want bbb and ccc on port 7001", held)
	}
	if announces.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", announces.Len())
	}
}

// TestAnnouncesReannouncesOnTheCadence proves a long-lived node refreshes what it
// advertises instead of letting the announce rot.
func TestAnnouncesReannouncesOnTheCadence(t *testing.T) {
	announcer := newFakeAnnouncer()
	announces := swarm.NewAnnounces(announcer, 20*time.Millisecond, nil)
	defer announces.Stop()
	announces.Hold([]string{"aaa"}, 7001)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go announces.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for announcer.counts() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("announce ran %d times in 2s, want repeated refreshes", announcer.counts())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if held := announcer.held(); len(held) != 1 || held["aaa"] != 7001 {
		t.Fatalf("held after refresh = %v, want aaa on 7001", held)
	}
}

// TestAnnouncesStopsCleanly proves graceful deregistration: when the node stops,
// nothing is left advertised and later holds are refused.
func TestAnnouncesStopsCleanly(t *testing.T) {
	announcer := newFakeAnnouncer()
	announces := swarm.NewAnnounces(announcer, time.Hour, nil)
	announces.Hold([]string{"aaa", "bbb"}, 7001)
	announces.Stop()
	if held := announcer.held(); len(held) != 0 {
		t.Fatalf("held after Stop = %v, want nothing", held)
	}
	announces.Hold([]string{"ccc"}, 7001)
	if held := announcer.held(); len(held) != 0 {
		t.Fatalf("a stopped announce set advertised %v", held)
	}
}

// TestAnnounceFailureIsReportedNotFatal proves §9.7: an unreachable DHT costs
// reachability, never a publication or a download.
func TestAnnounceFailureIsReportedNotFatal(t *testing.T) {
	announcer := newFakeAnnouncer()
	announcer.fail = errors.New("no dht node answered")
	var warnings []string
	announces := swarm.NewAnnounces(announcer, time.Hour, func(line string) {
		warnings = append(warnings, line)
	})
	announces.Hold([]string{"aaa"}, 7001)
	if len(warnings) != 1 {
		t.Fatalf("announce failure produced %d warnings (%v), want 1", len(warnings), warnings)
	}
	if announces.Len() != 0 {
		t.Fatalf("a failed announce was recorded as held")
	}
	// The node keeps trying: a later hold that works is announced normally.
	announcer.mu.Lock()
	announcer.fail = nil
	announcer.mu.Unlock()
	announces.Hold([]string{"aaa"}, 7001)
	if announces.Len() != 1 {
		t.Fatalf("Len() = %d after a successful announce, want 1", announces.Len())
	}
}

// counts reports how many announces were started.
func (f *fakeAnnouncer) counts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}
