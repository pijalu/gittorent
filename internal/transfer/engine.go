// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package transfer is the daemon's shared transfer engine: one torrent client
// that seeds every repository the daemon knows, from wherever its bytes live,
// and that fetches on behalf of client commands without ever letting those
// commands own — or stop — the swarm participation the daemon is for
// (plan/daemon.md §4).
//
// The ownership inversion from direct mode is the package's reason to exist.
// A direct fetch result owns its serving peer and closes it; the engine owns
// the peer, and a fetch returns only a lease. Closing a lease abandons one
// caller's interest in one transfer: the client command exits, the daemon goes
// on seeding, which is the server reason: Seeding.
package transfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// ErrClosed reports work offered to an engine that is shutting down.
var ErrClosed = errors.New("transfer engine is closed")

// ErrNotSeeded reports a release for a torrent the engine does not seed.
var ErrNotSeeded = errors.New("torrent is not seeded by this engine")

// ErrBadRoot reports a seeding root the engine cannot use.
var ErrBadRoot = errors.New("bad seeding root")

// ErrRootConflict reports two directories claiming one info-hash's bytes.
var ErrRootConflict = errors.New("info-hash already bound to a different root")

// FetchSpec names one transfer; it is the direct-mode spec, so the engine
// accepts exactly what a peer accepts.
type FetchSpec = torrentx.FetchSpec

// Config describes one engine.
type Config struct {
	// DataDir is where the engine's own fetches land: the daemon's persistent
	// cache on a remote server, or the shared got cache locally. It is the
	// fallback root for info-hashes nothing else owns.
	DataDir string
	// ListenAddr is the BitTorrent listen address; empty means a random port.
	ListenAddr string
	// Public serves on every interface with discovery enabled, which is what a
	// daemon that seeds to the network needs. The zero value keeps the engine
	// on loopback with discovery off, which is what tests need.
	Public bool
	// Limits bounds what the engine's peer may consume.
	Limits torrentx.Limits
	// Trackers are announce URL tiers (BEP 12) merged into every torrent the
	// engine mounts; they are the daemon's `--tracker` configuration.
	Trackers [][]string
	// NoTrackers is the daemon's --no-tracker switch, including suppression of
	// announce URLs already present in old metainfo.
	NoTrackers bool
	// Announcer hands seed info-hashes to discovery (DHT). A nil announcer
	// keeps the engine out of the DHT entirely.
	Announcer swarm.Announcer
	// AnnounceInterval is the announce refresh period; zero means the swarm
	// default.
	AnnounceInterval time.Duration
	// Warn receives discovery complaints; nil discards them.
	Warn func(string)
}

// seedEntry is one registration of one torrent on the engine.
type seedEntry struct {
	info artifact.Info
	root string
	refs int
	// mi is the metainfo bytes of this registration, kept so a coordinated
	// quiesce (cache prune) can re-seed exactly what it released.
	mi []byte
}

// Engine is the daemon's transfer ownership: one torrent client, the storage
// that routes every torrent to the directory owning its bytes, and the
// announce set that advertises what is seeded.
type Engine struct {
	peer     *torrentx.Peer
	storage  *rootStorage
	announce *swarm.Announces
	stopDHT  context.CancelFunc
	port     int

	mu     sync.Mutex
	seeds  map[string]*seedEntry
	closed bool

	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
}

// New starts an engine. The data directory is created if needed; the torrent
// socket is opened before New returns, so callers can read the port and
// announce it.
func New(cfg Config) (*Engine, error) {
	if cfg.DataDir == "" {
		return nil, fmt.Errorf("%w: engine data directory is empty", ErrBadRoot)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create engine data directory %s: %w", cfg.DataDir, err)
	}
	routing := newRootStorage()
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:    cfg.DataDir,
		ListenAddr: cfg.ListenAddr,
		Public:     cfg.Public,
		Limits:     cfg.Limits,
		Trackers:   cfg.Trackers,
		NoTrackers: cfg.NoTrackers,
		Storage:    routing,
	})
	if err != nil {
		return nil, err
	}
	port, err := peer.Port()
	if err != nil {
		_ = peer.Close()
		return nil, err
	}
	engine := &Engine{
		peer:    peer,
		storage: routing,
		port:    port,
		seeds:   make(map[string]*seedEntry),
		done:    make(chan struct{}),
	}
	if cfg.Announcer != nil {
		engine.announce = swarm.NewAnnounces(cfg.Announcer, cfg.AnnounceInterval, cfg.Warn)
		dhtCtx, cancel := context.WithCancel(context.Background())
		engine.stopDHT = cancel
		go engine.announce.Run(dhtCtx)
	}
	return engine, nil
}

// Seed registers one artifact for persistent seeding from root, verifying the
// bytes before the engine serves them. Registrations are refcounted: seeding
// what is already seeded from the same root only counts another holder, and
// the torrent stops being served when the last holder releases it.
func (e *Engine) Seed(ctx context.Context, root string, miBytes []byte) (artifact.Info, error) {
	cleaned, err := cleanRoot(root)
	if err != nil {
		return artifact.Info{}, err
	}
	hash, info, err := descriptorHash(miBytes)
	if err != nil {
		return artifact.Info{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return artifact.Info{}, ErrClosed
	}
	if entry, ok := e.seeds[info.InfoHash]; ok {
		if entry.root != cleaned {
			return artifact.Info{}, fmt.Errorf("%w: %s is seeded from %s, not %s",
				ErrRootConflict, info.InfoHash, entry.root, cleaned)
		}
		entry.refs++
		return entry.info, nil
	}
	if err := e.storage.Bind(hash, cleaned); err != nil {
		return artifact.Info{}, err
	}
	held, err := e.peer.HoldIn(ctx, cleaned, miBytes)
	if err != nil {
		e.storage.Unbind(hash)
		return artifact.Info{}, fmt.Errorf("seed %s: %w", info.Name, err)
	}
	e.seeds[info.InfoHash] = &seedEntry{info: held, root: cleaned, refs: 1, mi: miBytes}
	if e.announce != nil {
		e.announce.Add([]string{info.InfoHash}, e.port)
	}
	return held, nil
}

// ReleaseRoot unregisters every seed whose bytes come from root — the quiesce
// step of a coordinated prune (§9). It returns the metainfos that were being
// served, so the caller can re-seed exactly what survived; other roots keep
// serving untouched. Releasing a root with no seeds is not an error.
func (e *Engine) ReleaseRoot(root string) ([][]byte, error) {
	cleaned, err := cleanRoot(root)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	var released [][]byte
	for hash, entry := range e.seeds {
		if entry.root != cleaned {
			continue
		}
		// One release per info-hash regardless of holder count: the prune owns
		// the directory for the duration, so every holder loses it together.
		e.peer.Drop(hash)
		var mh metainfo.Hash
		_ = mh.FromHexString(entry.info.InfoHash)
		e.storage.Unbind(mh)
		released = append(released, entry.mi)
		delete(e.seeds, hash)
	}
	if e.announce != nil && len(released) > 0 {
		e.announce.Hold(e.seededHashes(), e.port)
	}
	// With every binding to this root gone, its file storage closes too: the
	// prune is about to delete or rewrite the directory's files, which Windows
	// cannot do while they are open.
	if err := e.storage.ReleaseRoot(cleaned); err != nil {
		return released, err
	}
	return released, nil
}

// Unseed releases one registration. The last release stops the engine serving
// and advertising the torrent; the bytes on disk are nobody's business here —
// they belong to the repository or cache that owns them.
func (e *Engine) Unseed(miBytes []byte) error {
	hash, info, err := descriptorHash(miBytes)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	entry, ok := e.seeds[info.InfoHash]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotSeeded, info.InfoHash)
	}
	entry.refs--
	if entry.refs > 0 {
		return nil
	}
	delete(e.seeds, info.InfoHash)
	// The peer, the routing storage and the announce set never call back into
	// the engine, so holding e.mu across them cannot deadlock. It keeps a
	// concurrent Seed from re-binding the hash mid-drop.
	e.peer.Drop(info.InfoHash)
	e.storage.Unbind(hash)
	if e.announce != nil {
		e.announce.Hold(e.seededHashes(), e.port)
	}
	return nil
}

// seededHashes lists the info-hashes still registered. Callers hold e.mu.
func (e *Engine) seededHashes() []string {
	hashes := make([]string, 0, len(e.seeds))
	for hash := range e.seeds {
		hashes = append(hashes, hash)
	}
	return hashes
}

// Fetch starts one transfer on the shared peer and hands back a lease. The
// lease is one caller's interest in one transfer: closing it abandons the
// transfer but neither stops the peer nor drops a torrent the engine seeds.
func (e *Engine) Fetch(ctx context.Context, spec FetchSpec) (*Lease, error) {
	hash, _, err := descriptorHash(spec.Metainfo)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	// The torrent's bytes live in the root that owns the info-hash — an
	// already-seeded repository, or the engine's own directory when this
	// engine is the one downloading. Verification must hash those bytes.
	spec.DataDir = e.storage.BindOrFallback(hash, e.dataDir())
	fetchCtx, cancel := context.WithCancel(ctx)
	lease := &Lease{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(lease.done)
		lease.path, lease.err = e.peer.Fetch(fetchCtx, spec)
	}()
	return lease, nil
}

// dataDir is the engine's own directory. It is fixed at New, so no lock.
func (e *Engine) dataDir() string { return e.peer.DataDir() }

// Lease is one caller's interest in one transfer on the engine.
type Lease struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once

	path string
	err  error
}

// Wait blocks until the transfer ends and reports the artifact path, the way a
// direct-mode fetch does.
func (l *Lease) Wait() (string, error) {
	<-l.done
	return l.path, l.err
}

// Close abandons the lease. A running transfer is cancelled; a finished one is
// left alone. Close never stops the engine's peer and never drops a seeded
// torrent — that is the ownership contract this package exists to prove.
// The error of an abandoned transfer is reported by Wait, not here.
func (l *Lease) Close() error {
	l.once.Do(func() {
		l.cancel()
		<-l.done
	})
	return nil
}

// Hashes lists every info-hash the engine's peer holds: seeds and in-flight
// fetches alike.
func (e *Engine) Hashes() []string { return e.peer.Hashes() }

// TrackerAnnouncing reports how many mounted torrents carry announce URLs —
// the tracker-announcing gauge behind the daemon's statistics.
func (e *Engine) TrackerAnnouncing() int64 { return e.peer.TrackerAnnouncing() }

// Addrs are the addresses the engine serves on.
func (e *Engine) Addrs() []string { return e.peer.Addrs() }

// Port is the port the engine's BitTorrent socket listens on.
func (e *Engine) Port() int { return e.port }

// Seeded reports how many registrations hold this info-hash.
func (e *Engine) Seeded(infoHash string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.seeds[infoHash]
	if !ok {
		return 0
	}
	return entry.refs
}

// Uploaded reports payload bytes sent for one info-hash.
func (e *Engine) Uploaded(infoHash string) int64 { return e.peer.Uploaded(infoHash) }

// Downloaded reports payload bytes received for one info-hash.
func (e *Engine) Downloaded(infoHash string) int64 { return e.peer.Downloaded(infoHash) }

// ActivePeers reports the peers currently exchanging this info-hash.
func (e *Engine) ActivePeers(infoHash string) int { return e.peer.ActivePeers(infoHash) }

// Close stops announcing, drops every registration and closes the shared
// peer. It is safe to call any number of times; every caller sees the same
// result. Client commands outliving the daemon fail in their own goroutines
// with ErrClosed on their next call.
func (e *Engine) Close() error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	e.closeOnce.Do(func() {
		if e.stopDHT != nil {
			e.stopDHT()
		}
		if e.announce != nil {
			e.announce.Stop()
		}
		err := e.peer.Close()
		if storageErr := e.storage.Close(); err == nil {
			err = storageErr
		}
		e.mu.Lock()
		e.closeErr = err
		e.mu.Unlock()
		close(e.done)
	})
	<-e.done
	return e.closeErr
}
