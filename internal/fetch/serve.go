// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

// Serving is the hybrid half of a fetch: one torrent peer that downloads the
// chunks it lacks and serves the ones it has verified, plus the announce set that
// tells the DHT where to find them (plan.md §9.6, G10 items 1 and 4).
//
// One peer for the whole run, not one per chunk, is what makes a clone a
// contribution: the socket, the port and every verified piece stay usable, so a
// node that fetched half a publication is already useful to the next one.
//
// Nothing here is on the verification path. A chunk is registered only after its
// digest matched, and announcing it only says where bytes are (§9.4).
type Serving struct {
	peer     *torrentx.Peer
	announce *swarm.Announces
	port     int
	warn     func(string)
}

// openServing starts the peer a fetch runs on and, when discovery is
// configured, the announce set it joins. Tracker carriers decide the peer's
// announce URLs: the locator's trackers (pointer array, magnet tr=) merged
// with the process-wide GOT_TRACKERS, and --no-announce silences every
// carrier (plan/tracker.md §3).
func openServing(ctx context.Context, opts Options) (*Serving, error) {
	dir := ChunkDir(opts.CacheDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create chunk cache directory: %w", err)
	}
	var selection trackerlist.Selection
	if !opts.NoAnnounce {
		var err error
		selection, err = trackerlist.Resolve(ctx, opts.CacheDir)
		if err != nil {
			return nil, err
		}
		if selection.Warning != nil {
			warnf(opts.Warn, "%v; using %s", selection.Warning, selection.Source)
		}
	}
	tiers := append(append([][]string(nil), selection.Tiers...), opts.Trackers...)
	if selection.Disabled {
		tiers = nil
	}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: dir, Public: true,
		Trackers: tiers, NoTrackers: selection.Disabled, NoAnnounce: opts.NoAnnounce})
	if err != nil {
		return nil, err
	}
	port, err := peer.Port()
	if err != nil {
		_ = peer.Close()
		return nil, err
	}
	serving := &Serving{peer: peer, port: port, warn: opts.Warn}
	if opts.Announce != nil {
		serving.announce = swarm.NewAnnounces(opts.Announce, swarm.AnnounceInterval, opts.Warn)
	}
	return serving, nil
}

// Peer exposes the transfer client, which the download path needs.
func (s *Serving) Peer() *torrentx.Peer { return s.peer }

// Close stops announcing and stops serving.
func (s *Serving) Close() {
	if s == nil {
		return
	}
	if s.announce != nil {
		s.announce.Stop()
	}
	if s.peer != nil {
		_ = s.peer.Close()
	}
}

// Hashes lists what this node can serve right now.
func (s *Serving) Hashes() []string {
	if s == nil || s.peer == nil {
		return nil
	}
	return s.peer.Hashes()
}

// hold registers a torrent whose bytes are verified and announces everything the
// peer now holds. A hold failure is reported, never fatal: serving is an addition
// to a fetch, so a node that cannot verify its own cache still clones.
func (s *Serving) hold(ctx context.Context, miBytes []byte) {
	if s == nil || s.peer == nil {
		return
	}
	if _, err := s.peer.Hold(ctx, miBytes); err != nil {
		warnf(s.warn, "serve cached chunk: %v", err)
		return
	}
	s.announceHeld()
}

// announceHeld advertises every torrent the peer holds at its port.
func (s *Serving) announceHeld() {
	if s.announce == nil {
		return
	}
	s.announce.Hold(s.peer.Hashes(), s.port)
}

// holdAll registers every torrent the cache already describes, so a client whose
// cache is complete serves it instead of starting empty.
func (s *Serving) holdAll(ctx context.Context) {
	if s == nil || s.peer == nil {
		return
	}
	metainfos, err := ChunkTorrents(ChunkDir(s.peer.DataDir()))
	if err != nil {
		warnf(s.warn, "read cached chunk torrents: %v", err)
		return
	}
	for _, miBytes := range metainfos {
		s.hold(ctx, miBytes)
	}
}

// ChunkTorrents lists the metainfo stored beside the chunks in a chunk cache.
// The metainfo is what makes a verified cache servable after the process that
// downloaded it has exited, so it is written next to the bytes and read back
// here instead of being re-derived.
func ChunkTorrents(dir string) ([][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".torrent") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	out := make([][]byte, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		out = append(out, data)
	}
	return out, nil
}

// PeerSource is the optional Source capability a discovery-backed resolver
// provides: the peers announced for one artifact's info-hash.
//
// It is consumed, not implemented, by fetch, and it is optional on purpose: a
// pointer or a magnet already carries its peers, so a source that cannot discover
// anything per info-hash simply does not declare it. Discovery may only decide
// who to ask, never what to accept (§9.4).
type PeerSource interface {
	PeersFor(ctx context.Context, infoHash string) ([]string, error)
}

// artifactPeers merges every peer source for one artifact into the set the
// transfer dials: the peers the locator carried, plus whatever discovery knows
// for this exact info-hash.
//
// The merge is what makes two seeders with disjoint chunk sets both count: the
// peer that served the snapshot need not hold chunk 7, and the peer that holds
// chunk 7 need not hold the snapshot.
func artifactPeers(ctx context.Context, opts Options, infoHash string, base []string) []string {
	hinted := append(append([]string(nil), base...), opts.Peers...)
	peers, rejected := swarm.Normalize(hinted, discoveredPeers(ctx, opts, infoHash))
	if len(rejected) > 0 && opts.Warn != nil {
		opts.Warn(fmt.Sprintf("ignoring %d undialable peer address(es) for %s", len(rejected), infoHash))
	}
	return peers
}

// discoveredPeers asks a discovery-capable source for one info-hash's peers.
func discoveredPeers(ctx context.Context, opts Options, infoHash string) []string {
	source, ok := opts.Source.(PeerSource)
	if !ok {
		return nil
	}
	peers, err := source.PeersFor(ctx, infoHash)
	if err != nil {
		warnf(opts.Warn, "discover peers for %s: %v", infoHash, err)
		return nil
	}
	return peers
}

// peerDiscovery returns the refresh function a running transfer polls, or nil
// when the source cannot discover peers per info-hash. Returning "nobody yet" is
// not an error there: the transfer keeps asking until it has the pieces.
func peerDiscovery(opts Options, infoHash string) func(context.Context) ([]string, error) {
	if _, ok := opts.Source.(PeerSource); !ok {
		return nil
	}
	return func(ctx context.Context) ([]string, error) {
		return discoveredPeers(ctx, opts, infoHash), nil
	}
}

// writeChunkMetainfo stores the torrent next to the chunk it describes. The name
// is a content address, so the file is exactly the one a re-fetch would derive.
func writeChunkMetainfo(dataDir string, miBytes []byte, want string) error {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, info.Name+".torrent")
	if err := os.WriteFile(path, miBytes, 0o600); err != nil {
		return fmt.Errorf("store metainfo for chunk %s: %w", want, err)
	}
	return nil
}

// warnf reports a degraded result when the caller asked to hear about it.
func warnf(warn func(string), format string, args ...any) {
	if warn == nil {
		return
	}
	warn(fmt.Sprintf(format, args...))
}
