// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/torrentx"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

// DefaultTimeout bounds one magnet resolution when the caller supplies none.
const DefaultTimeout = 2 * time.Minute

// ErrOffline reports a magnet whose peers are gone and whose snapshot is not
// cached locally.
var ErrOffline = errors.New("magnet could not be resolved and nothing is cached")

// Source resolves a magnet link into snapshot bytes and artifact metainfo. It
// satisfies the consumer interface `fetch.Source` structurally, so the whole
// verification pipeline runs unchanged on the magnet path.
//
// Everything it returns is untrusted: the snapshot signature and the signed
// digests remain the only things a consumer accepts.
type Source struct {
	// Link is the parsed magnet.
	Link Link
	// CacheRoot is the client cache root; snapshot torrents download beneath it.
	CacheRoot string
	// Timeout bounds each transfer when the caller's context has no deadline.
	Timeout time.Duration
	// Warn receives a degraded default-list refresh. Explicit list errors are
	// returned instead.
	Warn            func(string)
	processTrackers [][]string
	noTrackers      bool
	// Metainfo, when set, is the exact torrent bytes the caller already holds: the
	// user was handed a .torrent file instead of a link. Resolve then downloads with
	// that metainfo and skips the BEP-9 metadata exchange; every check the link path
	// performs still runs, so a torrent file is no more trusted than a link.
	Metainfo []byte

	// discovery is the swarm half of a peer-less resolution: it is nil for a
	// link that carries its own peer hints, which need no discovery at all, and
	// set by the locator wiring when the link names no peers but the DHT is
	// available. The swarm interface itself lives in swarm.go with the code
	// that uses it.
	discovery *swarmState
}

// AttachSwarm gives a peer-less link its discovery source. It must be called
// before the first Resolve, and only when the link carries no peer hints: a
// link that names its peers dials them directly and stays off the network
// around them, exactly as before.
func (s *Source) AttachSwarm(sw Swarm, warn func(string)) {
	if len(s.Link.Peers) > 0 {
		return
	}
	s.discovery = &swarmState{swarm: sw, warn: warn}
}

// NewSource parses a magnet link and prepares a resolver for it. Parsing here
// means a bad link fails before any network work or cache directory is created.
func NewSource(uri, cacheRoot string, timeout time.Duration) (*Source, error) {
	link, err := Parse(uri)
	if err != nil {
		return nil, err
	}
	if cacheRoot == "" {
		return nil, fmt.Errorf("magnet: no cache root configured")
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Source{Link: *link, CacheRoot: cacheRoot, Timeout: timeout}, nil
}

// String renders the canonical link, which is what a clone URLs carry.
func (s *Source) String() string { return s.Link.String() }

// dataDir is the download directory for the snapshot torrent named by the link.
func (s *Source) dataDir() string {
	return filepath.Join(s.CacheRoot, "magnets", s.Link.SnapshotInfoHash)
}

// locatorTiers wraps the link's flat tr list as the one announce tier a
// resolution reports downstream, so the fetch's serving peer announces on the
// same trackers the link named. Empty for a trackerless link.
func (s *Source) locatorTiers() [][]string {
	if len(s.Link.Trackers) == 0 {
		return nil
	}
	return [][]string{s.Link.Trackers}
}

// announceTiers combines process configuration with this link's own tr hints.
func (s *Source) announceTiers() [][]string {
	if s.noTrackers {
		return nil
	}
	return append(append([][]string(nil), s.processTrackers...), s.locatorTiers()...)
}

func (s *Source) configureTrackers(ctx context.Context) error {
	selection, err := trackerlist.Resolve(ctx, s.CacheRoot)
	if err != nil {
		return err
	}
	s.processTrackers = selection.Tiers
	s.noTrackers = selection.Disabled
	if selection.Warning != nil && s.Warn != nil {
		s.Warn(fmt.Sprintf("%v; using %s", selection.Warning, selection.Source))
	}
	return nil
}

// Resolve returns the snapshot torrent's bytes for this link. The cache is
// consulted first, which makes re-resolving a pinned link (an origin kept by a
// clone, a link pasted twice) instant instead of a two-minute wait for peers
// that owe nobody an answer.
//
// A cache entry written by a download keeps its metainfo beside it, so the
// cached bytes are re-verified against that torrent's piece hashes and against
// the info-hash the link names before they are returned - the same binding the
// download itself was under. An entry without its metainfo (a cache from an
// older build) is only name-checked here; the signature and the sequence guard
// downstream still refuse anything that is not exactly what the publisher
// signed.
func (s *Source) Resolve(ctx context.Context) (pointer.Snapshot, error) {
	dir := s.dataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return pointer.Snapshot{}, fmt.Errorf("create magnet cache %s: %w", dir, err)
	}
	if cached, cachedErr := s.cachedSnapshot(dir); cachedErr == nil {
		return cached, nil
	}
	if err := s.configureTrackers(ctx); err != nil {
		return pointer.Snapshot{}, err
	}
	if len(s.Metainfo) > 0 {
		return s.resolveExact(ctx, dir)
	}
	if s.discovered() {
		return s.resolveDiscovered(ctx)
	}
	info, miBytes, path, err := torrentx.DownloadByInfoHash(ctx, torrentx.ByInfoHashSpec{
		DataDir:    dir,
		InfoHash:   s.Link.SnapshotInfoHash,
		Peers:      s.Link.Peers,
		Trackers:   s.announceTiers(),
		NoTrackers: s.noTrackers,
		Timeout:    s.Timeout,
	})
	if err != nil {
		return s.fallback(dir, err)
	}
	if err := s.checkTorrent(info); err != nil {
		return pointer.Snapshot{}, err
	}
	bytes, err := readSnapshotFile(path, info.Length)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if err := s.checkContent(info, bytes); err != nil {
		return pointer.Snapshot{}, err
	}
	// Keep the metainfo beside the bytes: a magnet-cloned cache then holds
	// everything `got seed` needs to serve this snapshot later (§9.6).
	if err := storeMetainfo(dir, info, miBytes); err != nil {
		return pointer.Snapshot{}, err
	}
	return pointer.Snapshot{Bytes: bytes, Peers: s.Link.Peers, Trackers: s.locatorTiers()}, nil
}

// resolveDiscovered runs a peer-less resolution on the source's own hybrid
// peer: BEP-9 metadata first, then the bytes, every peer address coming from
// discovery because the link names none. When the snapshot is verified against
// its torrent, the peer holds and announces it, so a peer-less clone is a
// contribution like every other (§9.6).
func (s *Source) resolveDiscovered(ctx context.Context) (pointer.Snapshot, error) {
	peer, err := s.transferPeer()
	if err != nil {
		return pointer.Snapshot{}, err
	}
	info, miBytes, path, err := peer.FetchByInfoHash(ctx, torrentx.FetchSpec{
		InfoHash: s.Link.SnapshotInfoHash,
		Peers:    s.discoveryPeers(ctx, s.Link.SnapshotInfoHash),
		Discover: s.discover(s.Link.SnapshotInfoHash),
		Trackers: s.announceTiers(),
		Timeout:  s.Timeout,
	})
	if err != nil {
		return s.fallback(s.dataDir(), err)
	}
	if err := s.checkTorrent(info); err != nil {
		return pointer.Snapshot{}, err
	}
	bytes, err := readSnapshotFile(path, info.Length)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if err := s.checkContent(info, bytes); err != nil {
		return pointer.Snapshot{}, err
	}
	s.serve(miBytes)
	return pointer.Snapshot{Bytes: bytes, Peers: s.Link.Peers, Trackers: s.locatorTiers()}, nil
}

// resolveExact downloads the snapshot from metainfo the caller already holds. It is
// the .torrent-file path: the info dict does not have to be exchanged first, but the
// torrent is still checked against the link it was read into, its bytes are still
// checked against the torrent, and the snapshot is still checked against its name.
func (s *Source) resolveExact(ctx context.Context, dir string) (pointer.Snapshot, error) {
	info, err := artifact.Parse(s.Metainfo)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if info.InfoHash != s.Link.SnapshotInfoHash {
		return pointer.Snapshot{}, fmt.Errorf("%w: torrent file describes %s, the locator names %s",
			ErrBadMagnet, info.InfoHash, s.Link.SnapshotInfoHash)
	}
	if err := s.checkTorrent(info); err != nil {
		return pointer.Snapshot{}, err
	}
	path, err := s.downloadExact(ctx, dir, info)
	if err != nil {
		return s.fallback(dir, err)
	}
	bytes, err := readSnapshotFile(path, info.Length)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	if err := s.checkContent(info, bytes); err != nil {
		return pointer.Snapshot{}, err
	}
	s.serve(s.Metainfo)
	if err := storeMetainfo(dir, info, s.Metainfo); err != nil {
		return pointer.Snapshot{}, err
	}
	return pointer.Snapshot{Bytes: bytes, Peers: s.Link.Peers, Trackers: s.locatorTiers()}, nil
}

// downloadExact transfers a snapshot whose metainfo the caller already holds:
// a throwaway client dials the link's hints directly, while a discovery-backed
// source runs on its persistent peer so the bytes are held for the next
// consumer the moment they are verified.
func (s *Source) downloadExact(ctx context.Context, dir string, info artifact.Info) (string, error) {
	if !s.discovered() {
		return torrentx.Download(ctx, torrentx.DownloadSpec{
			DataDir:    dir,
			Metainfo:   s.Metainfo,
			Peers:      s.Link.Peers,
			Trackers:   s.announceTiers(),
			NoTrackers: s.noTrackers,
			Timeout:    s.Timeout,
		})
	}
	peer, err := s.transferPeer()
	if err != nil {
		return "", err
	}
	return peer.Fetch(ctx, torrentx.FetchSpec{
		InfoHash:   info.InfoHash,
		Metainfo:   s.Metainfo,
		Peers:      s.discoveryPeers(ctx, info.InfoHash),
		Discover:   s.discover(info.InfoHash),
		Trackers:   s.announceTiers(),
		WantSHA256: "",
		Timeout:    s.Timeout,
	})
}

// fallback explains a transfer that produced nothing: a cached copy of this pinned
// publication is still the answer, and without one the swarm is simply gone. The
// remedy names the two ways a peer-less link can reach somebody: a hint from the
// publisher, or a DHT to ask.
func (s *Source) fallback(dir string, cause error) (pointer.Snapshot, error) {
	if cached, cachedErr := s.cachedSnapshot(dir); cachedErr == nil {
		return cached, nil
	}
	if s.discovered() {
		return pointer.Snapshot{}, fmt.Errorf("%w: %v (no peer answered for %s; "+
			"ask the publisher to run `got serve` so the swarm has a member, or check GOT_DHT_BOOTSTRAP)",
			ErrOffline, cause, s.Link.SnapshotInfoHash)
	}
	return pointer.Snapshot{}, fmt.Errorf("%w: %v (peers %v are unreachable; ask the publisher to run `got serve` and share the link it prints)",
		ErrOffline, cause, s.Link.Peers)
}

// MetainfoFor resolves an artifact's info dict over BEP-9 from the link's peers
// and, when discovery is attached, from the swarm's announcements. The returned
// bytes are an untrusted hint until `fetch` checks them against the signed
// descriptor.
func (s *Source) MetainfoFor(ctx context.Context, infoHash string) ([]byte, error) {
	if err := s.configureTrackers(ctx); err != nil {
		return nil, err
	}
	if !s.discovered() {
		_, miBytes, err := torrentx.Metadata(ctx, torrentx.MetadataSpec{
			DataDir:    s.dataDir(),
			InfoHash:   infoHash,
			Peers:      s.Link.Peers,
			Trackers:   s.announceTiers(),
			NoTrackers: s.noTrackers,
			Timeout:    s.Timeout,
		})
		return miBytes, err
	}
	peer, err := s.transferPeer()
	if err != nil {
		return nil, err
	}
	_, miBytes, err := peer.Metadata(ctx, torrentx.FetchSpec{
		InfoHash: infoHash,
		Peers:    s.discoveryPeers(ctx, infoHash),
		Discover: s.discover(infoHash),
		Trackers: s.announceTiers(),
		Timeout:  s.Timeout,
	})
	return miBytes, err
}

// checkTorrent validates the snapshot torrent's shape before its bytes are used.
func (s *Source) checkTorrent(info artifact.Info) error {
	repository, sequence, err := SplitSnapshotName(info.Name)
	if err != nil {
		return err
	}
	if info.Length > snapshot.MaxSnapshotBytes {
		return fmt.Errorf("%w: snapshot torrent is %d bytes, limit is %d",
			artifact.ErrUnsafeMetainfo, info.Length, snapshot.MaxSnapshotBytes)
	}
	if s.Link.Name != "" && s.Link.Name != info.Name {
		return fmt.Errorf("%w: link names %q, torrent is %q", ErrBadMagnet, s.Link.Name, info.Name)
	}
	if s.Link.Length != 0 && s.Link.Length != info.Length {
		return fmt.Errorf("%w: link says %d bytes, torrent is %d", ErrBadMagnet, s.Link.Length, info.Length)
	}
	_ = repository
	_ = sequence
	return nil
}

// checkContent cross-checks the snapshot document against the torrent name it
// arrived in. The signature is verified later by `fetch`; this only proves the
// name and the content describe the same publication.
func (s *Source) checkContent(info artifact.Info, data []byte) error {
	repository, sequence, err := SplitSnapshotName(info.Name)
	if err != nil {
		return err
	}
	snap, err := snapshot.Decode(data)
	if err != nil {
		return err
	}
	if snap.Repository != repository || snap.Sequence != sequence {
		return fmt.Errorf("%w: torrent %q carries a snapshot for %s sequence %d",
			ErrBadMagnet, info.Name, snap.Repository, snap.Sequence)
	}
	return nil
}

// cachedSnapshot returns the cached bytes of the publication this link pins. A
// candidate is trusted exactly as far as it can be proven here: when its
// metainfo sits beside it, the bytes must hash to that torrent's pieces and the
// torrent must be the one the link names; without the metainfo only the name
// and the snapshot document's own cross-check remain, and the caller's
// signature and sequence checks do the rest.
func (s *Source) cachedSnapshot(dir string) (pointer.Snapshot, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return pointer.Snapshot{}, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		snapshot, ok := s.cachedEntry(dir, entry.Name())
		if ok {
			return snapshot, nil
		}
	}
	return pointer.Snapshot{}, fmt.Errorf("no cached snapshot in %s", dir)
}

// cachedEntry proves one cache file and returns its snapshot. Every refusal is
// silent: a cache holds several publications, so a file that fails a check for
// this link is simply not the candidate this link pins. The metainfo beside the
// bytes decides how far the proof goes — with it, the bytes must hash to the
// torrent's pieces and the torrent must be the one the link names; without it,
// the fabricated info still has to satisfy the link's own cross-checks.
func (s *Source) cachedEntry(dir, name string) (pointer.Snapshot, bool) {
	if _, _, err := SplitSnapshotName(name); err != nil {
		return pointer.Snapshot{}, false
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return pointer.Snapshot{}, false
	}
	info := artifact.Info{Name: name, Length: int64(len(data))}
	if miBytes, err := os.ReadFile(filepath.Join(dir, name+".torrent")); err == nil {
		parsed, ok := s.provenInfo(name, data, miBytes)
		if !ok {
			return pointer.Snapshot{}, false
		}
		info = parsed
	}
	if err := s.checkTorrent(info); err != nil {
		return pointer.Snapshot{}, false
	}
	if err := s.checkContent(info, data); err != nil {
		return pointer.Snapshot{}, false
	}
	return pointer.Snapshot{Bytes: data, Peers: s.Link.Peers, Trackers: s.locatorTiers(), Cached: true}, true
}

// provenInfo accepts cached bytes only when the metainfo beside them names the
// torrent the link pins and the bytes hash to that torrent's pieces.
func (s *Source) provenInfo(name string, data, miBytes []byte) (artifact.Info, bool) {
	parsed, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, false
	}
	if parsed.InfoHash != s.Link.SnapshotInfoHash || parsed.Name != name {
		return artifact.Info{}, false
	}
	if err := artifact.VerifyData(data, miBytes); err != nil {
		return artifact.Info{}, false
	}
	return parsed, true
}

// readSnapshotFile reads the downloaded snapshot with a hard bound.
func readSnapshotFile(path string, length int64) ([]byte, error) {
	if length > snapshot.MaxSnapshotBytes {
		return nil, fmt.Errorf("%w: snapshot is %d bytes, limit is %d",
			artifact.ErrUnsafeMetainfo, length, snapshot.MaxSnapshotBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read downloaded snapshot %s: %w", path, err)
	}
	if int64(len(data)) != length {
		return nil, fmt.Errorf("%w: snapshot is %d bytes, torrent says %d",
			artifact.ErrUnsafeMetainfo, len(data), length)
	}
	return data, nil
}

// storeMetainfo keeps a downloaded torrent's metainfo next to its bytes, so the
// cache can serve that exact torrent later without a metadata exchange.
func storeMetainfo(dir string, info artifact.Info, miBytes []byte) error {
	if len(miBytes) == 0 {
		return nil
	}
	path := filepath.Join(dir, info.Name+".torrent")
	if err := os.WriteFile(path, miBytes, 0o600); err != nil {
		return fmt.Errorf("store metainfo for %s: %w", info.Name, err)
	}
	return nil
}
