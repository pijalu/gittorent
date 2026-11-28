// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package swarm

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// AnnounceInterval is how often a node re-announces the torrents it holds.
// BEP-5 peer entries expire, so a live node refreshes well inside that window;
// plan.md §9.3 fixes the cadence at 30 minutes and every command shares it here
// so a doc and a constant cannot drift apart.
const AnnounceInterval = 30 * time.Minute

// Announcer advertises one info-hash at the address serving it, returning a
// function that stops advertising it. `internal/dhtx.Node` satisfies it.
//
// A node may hold torrents on more than one port (chunks and snapshot documents
// live in different data directories), which is why the port travels with every
// call instead of being configured once.
type Announcer interface {
	// Announce returns a function that stops the announcement.
	Announce(infoHash string, port int) (func(), error)
}

// Announces keeps every torrent a node holds advertised for as long as it runs:
// it announces on demand, re-announces on the shared cadence, logs a failure
// instead of failing the caller, and deregisters everything when it stops.
//
// Deregistration stops the announce traversals and lets the published peer
// entries expire. BEP-5 has no "unannounce_peer", so this is the honest form of
// a graceful departure: stop refreshing, and stop answering.
type Announces struct {
	announcer Announcer
	interval  time.Duration
	warn      func(string)

	mu    sync.Mutex
	held  map[string]int
	stops map[string]func()
	gone  bool
}

// NewAnnounces keeps torrents advertised through announcer. A nil warn discards
// reports; a nil interval means AnnounceInterval.
func NewAnnounces(announcer Announcer, interval time.Duration, warn func(string)) *Announces {
	if interval <= 0 {
		interval = AnnounceInterval
	}
	if warn == nil {
		warn = func(string) {}
	}
	return &Announces{
		announcer: announcer,
		interval:  interval,
		warn:      warn,
		held:      make(map[string]int),
		stops:     make(map[string]func()),
	}
}

// Hold advertises every hash on port and stops advertising any torrent the node
// no longer holds. It is safe to call repeatedly: an unchanged announce is left
// alone, so the caller can drive it from a scan without churning the DHT.
//
// It describes one node's complete set, which is why a node with more than one
// data directory (and therefore more than one port) uses Add per directory
// instead: replacing a set would drop the announcements of the other directory.
func (a *Announces) Hold(hashes []string, port int) {
	if a.announcer == nil || port <= 0 {
		return
	}
	want := make(map[string]int, len(hashes))
	for _, hash := range hashes {
		if hash != "" {
			want[hash] = port
		}
	}
	a.mu.Lock()
	if a.gone {
		a.mu.Unlock()
		return
	}
	drop := heldNotWanted(a.held, want)
	start := wantedNotHeld(a.held, want)
	a.mu.Unlock()
	a.dropAll(drop)
	for _, hash := range start {
		a.announceOne(hash, port)
	}
}

// Add advertises the hashes that are not advertised yet, on the given port, and
// leaves every other announce alone. A node that serves several data directories
// uses this once per directory.
func (a *Announces) Add(hashes []string, port int) {
	if a.announcer == nil || port <= 0 {
		return
	}
	a.mu.Lock()
	if a.gone {
		a.mu.Unlock()
		return
	}
	start := wantedNotHeld(a.held, hashPorts(hashes, port))
	a.mu.Unlock()
	for _, hash := range start {
		a.announceOne(hash, port)
	}
}

// hashPorts maps a hash list onto one port, skipping empty entries.
func hashPorts(hashes []string, port int) map[string]int {
	out := make(map[string]int, len(hashes))
	for _, hash := range hashes {
		if hash != "" {
			out[hash] = port
		}
	}
	return out
}

// announceOne starts advertising one info-hash at port, replacing a previous
// announce for the same hash on a different port.
func (a *Announces) announceOne(hash string, port int) {
	stop, err := a.announcer.Announce(hash, port)
	if err != nil {
		a.warn(fmt.Sprintf("announce %s: %v", hash, err))
		return
	}
	a.mu.Lock()
	if a.gone {
		a.mu.Unlock()
		stop()
		return
	}
	if old, ok := a.stops[hash]; ok {
		delete(a.stops, hash)
		go old()
	}
	a.stops[hash] = stop
	a.held[hash] = port
	a.mu.Unlock()
}

// dropAll stops the announces for the given hashes.
func (a *Announces) dropAll(hashes []string) {
	for _, hash := range hashes {
		a.mu.Lock()
		stop, ok := a.stops[hash]
		delete(a.stops, hash)
		delete(a.held, hash)
		a.mu.Unlock()
		if ok {
			stop()
		}
	}
}

// Run re-announces everything on the cadence until ctx ends, then deregisters.
// A failed refresh is logged and retried on the next tick: discovery is an
// addition, never a prerequisite (§9.3).
func (a *Announces) Run(ctx context.Context) {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.Stop()
			return
		case <-ticker.C:
			a.refresh()
		}
	}
}

// refresh re-announces what is held, replacing each announce with a fresh one.
func (a *Announces) refresh() {
	a.mu.Lock()
	held := make(map[string]int, len(a.held))
	for hash, port := range a.held {
		held[hash] = port
	}
	a.mu.Unlock()
	for hash, port := range held {
		a.rotate(hash, port)
	}
}

// rotate replaces one announce with a new one on the same port.
func (a *Announces) rotate(hash string, port int) {
	a.mu.Lock()
	stop, ok := a.stops[hash]
	delete(a.stops, hash)
	delete(a.held, hash)
	a.mu.Unlock()
	if ok {
		stop()
	}
	a.announceOne(hash, port)
}

// Stop deregisters every announce and refuses further ones.
func (a *Announces) Stop() {
	a.mu.Lock()
	a.gone = true
	stops := make([]func(), 0, len(a.stops))
	for hash, stop := range a.stops {
		stops = append(stops, stop)
		delete(a.stops, hash)
		delete(a.held, hash)
	}
	a.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// Len reports how many torrents are currently advertised.
func (a *Announces) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.held)
}

// heldNotWanted lists the announced hashes that are no longer held.
func heldNotWanted(held map[string]int, want map[string]int) []string {
	var drop []string
	for hash := range held {
		if _, ok := want[hash]; !ok {
			drop = append(drop, hash)
		}
	}
	return drop
}

// wantedNotHeld lists the hashes that still need an announce, including the
// ones whose port changed.
func wantedNotHeld(held map[string]int, want map[string]int) []string {
	var start []string
	for hash, port := range want {
		if current, ok := held[hash]; !ok || current != port {
			start = append(start, hash)
		}
	}
	return start
}
