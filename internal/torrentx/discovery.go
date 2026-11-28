// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/pijalu/gittorent/internal/artifact"
)

// This file is the peer-refresh half of a transfer: while a torrent is being
// fetched, discovery keeps being asked for addresses so "nobody yet" is a wait
// rather than an error (plan.md §9.3, G10 item 2), and a failure to find anybody
// is reported as the availability problem it is, never as an integrity one.

// discovery is the peer-refresh loop a running transfer runs: it asks the
// discovery function for addresses and adds the ones the transfer does not have
// yet, until the transfer ends. It exists so "nobody yet" is a wait rather than
// an error (G10 item 2).
type discovery struct {
	done   chan struct{}
	cancel context.CancelFunc
	hints  []torrent.PeerInfo
	added  bool
	mu     sync.Mutex
}

// startDiscovery runs the refresh loop over the peers the caller already has.
//
// The loop runs even when there is nothing to discover, because a hint peer is not a
// connection: a seeder at its per-torrent cap drops an arriving consumer, and without a
// retry that consumer waits forever instead of queueing for a slot. Re-offering the same
// hints is harmless — the client ignores addresses it already has — and it is the only
// thing that brings a starved transfer back once discovery is off (`--offline`) or was
// never configured.
func startDiscovery(ctx context.Context, t *torrent.Torrent, spec FetchSpec, hints []torrent.PeerInfo) *discovery {
	d := &discovery{done: make(chan struct{}), hints: hints}
	if spec.Discover == nil && len(hints) == 0 {
		close(d.done)
		return d
	}
	own, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	go d.run(own, t, spec)
	return d
}

// run polls discovery until the transfer ends, adding new addresses as they
// appear and reporting lookup failures without failing the transfer.
func (d *discovery) run(ctx context.Context, t *torrent.Torrent, spec FetchSpec) {
	defer close(d.done)
	ticker := time.NewTicker(peerRefresh)
	defer ticker.Stop()
	known := make(map[string]struct{})
	for {
		d.reoffer(t)
		d.poll(ctx, t, spec, known)
		select {
		case <-ctx.Done():
			return
		case <-t.Complete().On():
			return
		case <-ticker.C:
		}
	}
}

// reoffer hands the hint peers back to the client while the transfer has nobody to talk
// to. A seeder that is at its peer cap refuses the connection, and a refusal that is
// never retried is indistinguishable from a publisher that went away.
func (d *discovery) reoffer(t *torrent.Torrent) {
	if !reofferWhileStarved(t.Complete().Bool(), t.Stats().ActivePeers) {
		return
	}
	t.AddPeers(d.hints)
}

// reofferWhileStarved is the retry condition, separated so it can be tested without a
// swarm: an incomplete transfer with no active peer is the only state that needs a retry,
// and retrying a complete one would keep dialling after the work is done.
func reofferWhileStarved(complete bool, activePeers int) bool {
	return !complete && activePeers == 0
}

// poll asks discovery once and dials whatever is new.
func (d *discovery) poll(ctx context.Context, t *torrent.Torrent, spec FetchSpec, known map[string]struct{}) {
	if spec.Discover == nil {
		return
	}
	peers, err := spec.Discover(ctx)
	if err != nil && spec.Warn != nil {
		spec.Warn(fmt.Sprintf("discover peers for %s: %v", labelFor(spec, artifact.Info{}), err))
	}
	fresh := newPeers(peers, known)
	if len(fresh) == 0 {
		return
	}
	infos, err := peerInfos(fresh)
	if err != nil {
		return
	}
	t.AddPeers(infos)
	d.markAdded()
}

// markAdded records that the transfer has somewhere to go.
func (d *discovery) markAdded() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.added = true
}

// anyAdded reports whether discovery ever produced a peer.
func (d *discovery) anyAdded() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.added
}

// stop cancels the refresh loop and waits for it. Cancelling first matters: the
// loop may be inside an address lookup, and a finished transfer must not wait for
// a lookup it no longer needs.
func (d *discovery) stop() {
	if d.cancel != nil {
		d.cancel()
	}
	<-d.done
}

// explain turns a transfer failure into an availability failure with a remedy
// when discovery never found anybody, and leaves every other error alone so an
// integrity failure is never downgraded (§9.5).
func (d *discovery) explain(err error) error {
	if d.anyAdded() || errors.Is(err, ErrArtifactMismatch) {
		return err
	}
	if errors.Is(err, ErrDownloadTimeout) {
		return fmt.Errorf("%w: %w (ask the publisher to run `got serve`, pass --peer, or set GOT_DHT_BOOTSTRAP)",
			ErrNoPeers, err)
	}
	return err
}

// newPeers returns the addresses not seen before and records them.
func newPeers(peers []string, known map[string]struct{}) []string {
	var fresh []string
	for _, peer := range peers {
		if _, ok := known[peer]; ok {
			continue
		}
		known[peer] = struct{}{}
		fresh = append(fresh, peer)
	}
	sort.Strings(fresh)
	return fresh
}
