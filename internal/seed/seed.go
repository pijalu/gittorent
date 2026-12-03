// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package seed turns a client cache into a peer: every torrent the cache holds —
// the chunks it downloaded and the snapshot documents it resolved — is served and
// announced (plan.md §9.3, §9.6, G10 item 1).
//
// This is the half that makes the network self-sustaining. A node that verified
// bytes holds a content address, so those bytes are useful to anyone asking for
// the same address; a node that only downloads is a pure cost to the swarm. The
// metainfo makes that possible after the downloading process is long gone, which
// is why it is stored next to the bytes rather than re-derived.
package seed

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// torrentSuffix marks the metainfo a cache keeps beside each artifact.
const torrentSuffix = ".torrent"

// Group is one data directory and the torrents served from it. A cache needs at
// least two: chunks live in the content-addressed store shared by every
// repository, and snapshot documents live with the repository that resolved them.
type Group struct {
	// DataDir holds the files; every torrent name is a file name in it.
	DataDir string
	// Metainfos are the torrents served from DataDir, sorted by file name.
	Metainfos [][]byte
	// InfoHashes are the info-hashes of those torrents, in the same order.
	InfoHashes []string
}

// Options describe one serving node.
type Options struct {
	// CacheRoot is the cache to serve.
	CacheRoot string
	// ListenAddr is the torrent listen address (default: every interface, random port).
	ListenAddr string
	// Announce advertises the torrents served. Nil serves without advertising,
	// which is legal: you are then simply not findable (§9.3).
	Announce swarm.Announcer
	// Trackers are announce URL tiers merged into every mounted torrent
	// (--tracker, GOT_TRACKERS): the operator points the whole seed at its
	// tracker (plan/tracker.md §3 explicit configuration).
	Trackers [][]string
	// NoTrackers is --no-tracker: it suppresses every tracker carrier while
	// leaving DHT announces under the independent Announce/NoAnnounce controls.
	NoTrackers bool
	// NoAnnounce is the --no-announce switch: with it set, mounted torrents do
	// not announce to trackers either, whatever their metainfo names.
	NoAnnounce bool
	// Interval is the re-announce cadence; zero means swarm.AnnounceInterval.
	Interval time.Duration
	// Limits bounds what the server may consume. Zero fields mean unlimited, so a small
	// cache served from a laptop behaves as before.
	Limits torrentx.Limits
	// Warn receives one line per degraded result.
	Warn func(string)
}

// Server is a cache being served: one peer per data directory, one announce set
// for all of them.
type Server struct {
	peers        []*torrentx.Peer
	addrs        []string
	announce     *swarm.Announces
	warn         func(string)
	releaseCache func()
}

// Groups are the data directories and torrents a cache currently holds. The
// scan runs under the cache root's shared lock, so it never races a prune; a
// root that does not exist holds nothing.
func Scan(cacheRoot string) ([]Group, error) {
	if _, err := os.Stat(cacheRoot); os.IsNotExist(err) {
		return nil, nil
	}
	release, err := fetch.LockCache(cacheRoot, false)
	if err != nil {
		return nil, err
	}
	defer release()
	return scanLocked(cacheRoot)
}

// scanLocked is Scan without the lock. Serve calls it while already holding the
// lock for the server's whole life: acquiring a second shared lock on top would
// nest, and a nested request can queue behind a pending prune on Windows' FIFO
// lock queue and deadlock against itself.
func scanLocked(cacheRoot string) ([]Group, error) {
	snapshotDirs, err := cacheDirs(filepath.Join(cacheRoot, "dht"))
	if err != nil {
		return nil, err
	}
	magnetDirs, err := cacheDirs(filepath.Join(cacheRoot, "magnets"))
	if err != nil {
		return nil, err
	}
	groups := make([]Group, 0, 1+len(snapshotDirs)+len(magnetDirs))
	for _, dir := range append([]string{fetch.ChunkDir(cacheRoot)}, append(snapshotDirs, magnetDirs...)...) {
		group, err := scanGroup(dir)
		if err != nil {
			return nil, err
		}
		if len(group.Metainfos) > 0 {
			groups = append(groups, group)
		}
	}
	return groups, nil
}

// cacheDirs lists the per-repository (or per-snapshot) directories under a cache
// root. Both a DHT resolution and a magnet link leave the snapshot torrent there.
func cacheDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read cache directory %s: %w", root, err)
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

// scanGroup reads the metainfo stored in one data directory.
func scanGroup(dir string) (Group, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Group{}, nil
		}
		return Group{}, fmt.Errorf("read cache directory %s: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), torrentSuffix) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	group := Group{DataDir: dir, Metainfos: make([][]byte, 0, len(names)), InfoHashes: make([]string, 0, len(names))}
	for _, name := range names {
		miBytes, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return Group{}, fmt.Errorf("read %s: %w", name, err)
		}
		info, err := artifact.Parse(miBytes)
		if err != nil {
			// A cache is untrusted local state: one unreadable torrent must not
			// stop the node from serving the rest.
			continue
		}
		group.Metainfos = append(group.Metainfos, miBytes)
		group.InfoHashes = append(group.InfoHashes, info.InfoHash)
	}
	return group, nil
}

// Serve starts serving every torrent the cache holds. An empty cache is not an
// error: the node is simply idle until it downloads something.
//
// The server holds the cache root's shared lock for as long as it serves, so
// `got cache prune` waits instead of deleting a pack a peer has open; Close
// releases it after the peers have stopped.
func Serve(ctx context.Context, opts Options) (*Server, error) {
	if err := os.MkdirAll(opts.CacheRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create cache root %s: %w", opts.CacheRoot, err)
	}
	release, err := fetch.LockCache(opts.CacheRoot, false)
	if err != nil {
		return nil, err
	}
	groups, err := scanLocked(opts.CacheRoot)
	if err != nil {
		release()
		return nil, err
	}
	server := &Server{warn: warnOr(opts.Warn), releaseCache: release}
	server.announce = swarm.NewAnnounces(opts.Announce, opts.Interval, opts.Warn)
	for _, group := range groups {
		peer, err := holdGroup(ctx, group, opts)
		if err != nil {
			server.Close()
			return nil, err
		}
		if peer != nil {
			server.peers = append(server.peers, peer)
			server.announce.Add(group.InfoHashes, mustPort(peer))
			server.addrs = append(server.addrs, peer.Addrs()...)
		}
	}
	go server.announce.Run(ctx)
	return server, nil
}

// holdGroup starts one peer for a group and registers its verified torrents.
func holdGroup(ctx context.Context, group Group, opts Options) (*torrentx.Peer, error) {
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: group.DataDir, ListenAddr: opts.ListenAddr, Public: true,
		Limits: opts.Limits, Trackers: opts.Trackers, NoTrackers: opts.NoTrackers, NoAnnounce: opts.NoAnnounce})
	if err != nil {
		return nil, err
	}
	for i, miBytes := range group.Metainfos {
		if _, err := peer.Hold(ctx, miBytes); err != nil {
			warnf(opts.Warn, "serve %s: %v (skipped)", group.InfoHashes[i], err)
		}
	}
	return peer, nil
}

// mustPort reads the peer's dialable port, which OpenPeer guarantees.
func mustPort(peer *torrentx.Peer) int {
	port, err := peer.Port()
	if err != nil {
		return 0
	}
	return port
}

// Addrs are the dialable addresses this node serves on: what another peer has to
// be told, and what a status line prints so an operator can share them.
func (s *Server) Addrs() []string { return append([]string(nil), s.addrs...) }

// Hashes lists every info-hash this node serves.
func (s *Server) Hashes() []string {
	var hashes []string
	for _, peer := range s.peers {
		hashes = append(hashes, peer.Hashes()...)
	}
	return hashes
}

// Uploaded reports the payload bytes this node has sent for one info-hash.
func (s *Server) Uploaded(infoHash string) int64 {
	for _, peer := range s.peers {
		if uploaded := peer.Uploaded(infoHash); uploaded > 0 {
			return uploaded
		}
	}
	return 0
}

// Close stops announcing and stops serving every peer, then releases the
// cache-root lock. Peers stop first: they are the reason the cache was locked.
func (s *Server) Close() {
	if s == nil {
		return
	}
	if s.announce != nil {
		s.announce.Stop()
	}
	for _, peer := range s.peers {
		_ = peer.Close()
	}
	s.peers = nil
	if s.releaseCache != nil {
		s.releaseCache()
		s.releaseCache = nil
	}
}

// ErrNothingToServe reports a cache with no servable torrent at all. It is a
// usage error: there is nothing to do, and saying so beats hanging.
var ErrNothingToServe = errors.New("cache holds no servable torrent")

// Check refuses a cache with nothing to serve, so a command can fail fast instead
// of sitting idle and looking broken.
func Check(server *Server) error {
	if server == nil || len(server.Hashes()) == 0 {
		return ErrNothingToServe
	}
	return nil
}

// warnOr keeps a nil sink cheap.
func warnOr(warn func(string)) func(string) {
	if warn != nil {
		return warn
	}
	return func(string) {}
}

// warnf reports one degraded result.
func warnf(warn func(string), format string, args ...any) {
	if warn == nil {
		return
	}
	warn(fmt.Sprintf(format, args...))
}
