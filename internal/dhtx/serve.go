// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// This file is the serving half of a DHT resolution: the single torrent peer a
// resolver transfers on, the announces that keep what it holds findable, and the
// per-info-hash peer lookups the fetch side asks for. It is deliberately apart
// from resolve.go, which owns the item and snapshot verification path, because the
// two have opposite failure rules: an unverified item is fatal, an unannounced
// torrent is merely unreachable (plan.md §9.4, §9.7).

// peerHint is one cached peer lookup: which addresses were announced for an
// info-hash, and when that answer was still believed. A transfer polls discovery
// while it runs, so an answer that is a second old is reused instead of being
// looked up again.
type peerHint struct {
	peers  []string
	expiry time.Time
}

// hintTTL is how long a peer lookup is trusted before it is asked again.
const hintTTL = 3 * time.Second

// Close releases the torrent peer the resolver served from and the DHT node.
func (r *Resolver) Close() error {
	r.closePeer()
	if r.Node == nil {
		return nil
	}
	return r.Node.Close()
}

// closePeer releases only what the resolver opened itself: the torrent peer and the
// announce set that keeps its pieces findable. The DHT node is handed in by the
// caller, so it is the caller's to close; doing it here would let a resolver that
// borrowed a node shut that node down under its owner. Closing twice is safe and
// does nothing the second time.
func (r *Resolver) closePeer() {
	r.mu.Lock()
	peer, announce := r.peer, r.announce
	r.peer, r.announce = nil, nil
	r.mu.Unlock()
	if announce != nil {
		announce.Stop()
	}
	if peer != nil {
		_ = peer.Close()
	}
}

// Announce advertises a torrent through the resolver's DHT node, which is what
// lets a consumer that verified bytes be found by the next node (§9.6). It makes
// a Resolver usable as the fetch side's announce target, so one node does both
// halves of the exchange.
func (r *Resolver) Announce(infoHash string, port int) (func(), error) {
	return r.Node.Announce(infoHash, port)
}

// PeersFor returns the peers announced for one artifact info-hash. The fetch side
// asks per chunk, which is what lets two seeders holding disjoint chunk sets both
// contribute: neither has to hold the whole publication.
func (r *Resolver) PeersFor(ctx context.Context, infoHash string) ([]string, error) {
	discovered, err := r.peers(ctx, infoHash)
	if err != nil && len(r.Peers) == 0 {
		return nil, fmt.Errorf("discover peers for %s: %w", infoHash, err)
	}
	peers, rejected := swarm.Normalize(r.Peers, discovered, r.rememberedPeers())
	if len(rejected) > 0 {
		r.warnf("ignoring %d undialable peer hint(s) for %s", len(rejected), infoHash)
	}
	return peers, nil
}

// transferPeer returns the resolver's single torrent peer, opening it on first
// use so the socket and the port survive across the snapshot and every chunk.
func (r *Resolver) transferPeer() (*torrentx.Peer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.peer != nil {
		return r.peer, nil
	}
	if err := os.MkdirAll(r.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create dht cache %s: %w", r.DataDir, err)
	}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: r.DataDir, Public: true})
	if err != nil {
		return nil, err
	}
	r.peer = peer
	return peer, nil
}

// serve registers a torrent the resolver holds, stores its metainfo beside the
// bytes and advertises it. Serving is an addition: a failure is reported and the
// resolution stands.
func (r *Resolver) serve(miBytes []byte) {
	if len(miBytes) == 0 {
		return
	}
	peer, err := r.transferPeer()
	if err != nil {
		return
	}
	info, err := peer.Hold(context.Background(), miBytes)
	if err != nil {
		r.warnf("serve resolved snapshot: %v", err)
		return
	}
	if err := persistSnapshotMetainfo(peer.DataDir(), miBytes, info); err != nil {
		r.warnf("%v", err)
	}
	port, err := peer.Port()
	if err != nil {
		return
	}
	r.announceLocked(peer.Hashes(), port)
}

// announceLocked keeps the given hashes advertised through the resolver's node.
func (r *Resolver) announceLocked(hashes []string, port int) {
	r.mu.Lock()
	announces := r.announce
	if announces == nil {
		announces = swarm.NewAnnounces(r, swarm.AnnounceInterval, r.Warn)
		r.announce = announces
	}
	r.mu.Unlock()
	announces.Hold(hashes, port)
}

// persistSnapshotMetainfo stores the snapshot's torrent next to its bytes so a
// later run of `got seed` can serve it without a metadata exchange.
func persistSnapshotMetainfo(dir string, miBytes []byte, info artifact.Info) error {
	if len(miBytes) == 0 {
		return nil
	}
	path := filepath.Join(dir, info.Name+".torrent")
	if err := os.WriteFile(path, miBytes, 0o600); err != nil {
		return fmt.Errorf("store metainfo for %s: %w", info.Name, err)
	}
	return nil
}

// hint returns a peer answer that is still fresh enough to reuse.
func (r *Resolver) hint(infoHash string) ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.hints[infoHash]
	if !ok || time.Now().After(entry.expiry) {
		return nil, false
	}
	return append([]string(nil), entry.peers...), true
}

// storeHint remembers one peer answer for hintTTL.
func (r *Resolver) storeHint(infoHash string, peers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hints == nil {
		r.hints = make(map[string]peerHint)
	}
	r.hints[infoHash] = peerHint{peers: append([]string(nil), peers...), expiry: time.Now().Add(hintTTL)}
}

// discover is the peer-refresh function a transfer polls: a seeder that appears
// or replaces a vanished one is picked up without restarting the transfer.
func (r *Resolver) discover(infoHash string) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		return r.PeersFor(ctx, infoHash)
	}
}
