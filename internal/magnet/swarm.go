// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// Swarm is what a magnet source needs when its link names no peers: who holds
// the torrents of this publication, and where to say the same about itself. It
// is declared here because the magnet path needs it, and satisfied elsewhere —
// a DHT node — because the magnet package must not depend on a discovery
// mechanism to compile. Everything a Swarm returns is a hint: no answer ever
// changes what the consumer accepts (§9.4).
type Swarm interface {
	// PeersFor returns the peers announced for one info-hash. Returning nobody
	// is a bounded wait, not an error: a transfer keeps asking until the
	// timeout, and the swarm may be mid-announce.
	PeersFor(ctx context.Context, infoHash string) ([]string, error)
	// Announce advertises the torrent port holding infoHash until the returned
	// stop function runs. Every holder announces (§9.6): a client that verified
	// bytes is exactly what the next consumer needs.
	Announce(infoHash string, port int) (func(), error)
}

// swarmState is the half of a magnet source that exists only when the link
// carries no peer hints and a Swarm was attached: one persistent hybrid peer on
// the magnet's cache directory, which downloads the snapshot, then holds and
// announces it, plus the announce set that keeps it findable. It mirrors the
// serving half of a DHT resolution so a peer-less magnet clone is a
// contribution like every other (§9.6), never a pure download.
type swarmState struct {
	swarm Swarm
	warn  func(string)
	mu    sync.Mutex
	peer  *torrentx.Peer
	held  *swarm.Announces
	once  sync.Once
}

// discovered reports whether discovery is attached to this source.
func (s *Source) discovered() bool { return s.discovery != nil && s.discovery.swarm != nil }

// discoveryPeers merges the link's hints with what discovery answers for one
// info-hash. The hints stay in the set — a known address is always worth trying
// — and swarm.Normalize caps the union.
func (s *Source) discoveryPeers(ctx context.Context, infoHash string) []string {
	discovered, err := s.discovery.swarm.PeersFor(ctx, infoHash)
	if err != nil && s.discovery.warn != nil {
		s.discovery.warn(fmt.Sprintf("discover peers for %s: %v", infoHash, err))
	}
	peers, rejected := swarm.Normalize(s.Link.Peers, discovered)
	if len(rejected) > 0 && s.discovery.warn != nil {
		s.discovery.warn(fmt.Sprintf("ignoring %d undialable peer address(es) for %s", len(rejected), infoHash))
	}
	return peers
}

// discover is the peer-refresh function a running transfer polls, so a seeder
// that appears mid-transfer is picked up without restarting it.
func (s *Source) discover(infoHash string) func(context.Context) ([]string, error) {
	if !s.discovered() {
		return nil
	}
	return func(ctx context.Context) ([]string, error) {
		return s.discoveryPeers(ctx, infoHash), nil
	}
}

// PeersFor returns the peers that may hold one info-hash: the link's hints plus
// whatever discovery answers. The fetch side asks per artifact chunk, which is
// what lets two seeders with disjoint chunk sets both contribute.
func (s *Source) PeersFor(ctx context.Context, infoHash string) ([]string, error) {
	if !s.discovered() {
		return append([]string(nil), s.Link.Peers...), nil
	}
	return s.discoveryPeers(ctx, infoHash), nil
}

// transferPeer returns the persistent peer a discovery-backed resolution runs
// on, opening it on first use. The peer is public, like a DHT resolution's, so
// inbound connections reach the pieces it verified.
func (s *Source) transferPeer() (*torrentx.Peer, error) {
	d := s.discovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peer != nil {
		return d.peer, nil
	}
	if err := os.MkdirAll(s.dataDir(), 0o700); err != nil {
		return nil, fmt.Errorf("create magnet cache %s: %w", s.dataDir(), err)
	}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: s.dataDir(), Public: true,
		Trackers: s.announceTiers(), NoTrackers: s.noTrackers})
	if err != nil {
		return nil, err
	}
	d.peer = peer
	return peer, nil
}

// serve holds the snapshot torrent the resolution just downloaded and announces
// it. Serving is an addition, never a condition: a failure is reported and the
// resolution stands.
func (s *Source) serve(miBytes []byte) {
	if !s.discovered() || len(miBytes) == 0 {
		return
	}
	peer, err := s.transferPeer()
	if err != nil {
		s.warnOpen("serve resolved snapshot", err)
		return
	}
	info, err := peer.Hold(context.Background(), miBytes)
	if err != nil {
		s.warnf("serve resolved snapshot: %v", err)
		return
	}
	if err := storeMetainfo(s.dataDir(), info, miBytes); err != nil {
		s.warnf("%v", err)
	}
	port, err := peer.Port()
	if err != nil {
		return
	}
	s.announce(peer.Hashes(), port)
}

// announce keeps the given hashes advertised through the source's swarm.
func (s *Source) announce(hashes []string, port int) {
	d := s.discovery
	d.mu.Lock()
	held := d.held
	if held == nil {
		held = swarm.NewAnnounces(d.swarm, swarm.AnnounceInterval, d.warn)
		d.held = held
	}
	d.mu.Unlock()
	held.Hold(hashes, port)
}

// Close releases the persistent peer and its announces. It is safe to call
// twice, and a source without discovery has nothing to close.
func (s *Source) Close() error {
	if s.discovery == nil {
		return nil
	}
	s.discovery.once.Do(func() {
		d := s.discovery
		d.mu.Lock()
		held, peer := d.held, d.peer
		d.held, d.peer = nil, nil
		d.mu.Unlock()
		if held != nil {
			held.Stop()
		}
		if peer != nil {
			_ = peer.Close()
		}
	})
	return nil
}

// warnf reports a degraded result when the caller asked to hear about it.
func (s *Source) warnf(format string, args ...any) {
	if s.discovery == nil || s.discovery.warn == nil {
		return
	}
	s.discovery.warn(fmt.Sprintf(format, args...))
}

// warnOpen is warnf for the errors an open call returns directly.
func (s *Source) warnOpen(what string, err error) {
	s.warnf("%s: %v", what, err)
}
