// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
)

// ErrNoPeers reports a torrent nobody offered to serve: discovery was given its
// time and returned nobody, or the caller supplied no addresses at all. It is an
// availability failure, never an integrity one (plan.md §9.5, §9.7).
var ErrNoPeers = errors.New("no peers available for torrent")

// peerRefresh is how often a running transfer asks discovery for more peers. It
// is short enough that a seeder appearing mid-transfer is used, and long enough
// that a swarm does not turn discovery into a busy loop.
const peerRefresh = 700 * time.Millisecond

// PeerConfig describes one hybrid peer: a data directory, a listen address, and
// whether it uploads what it holds.
type PeerConfig struct {
	// DataDir holds every file the peer serves or downloads.
	DataDir string
	// ListenAddr is the TCP listen address; empty means every interface on a random
	// port, so a peer started by a publisher accepts inbound connections.
	ListenAddr string
	// NoSeed keeps the peer from uploading. A swarm peer seeds, because a node
	// that verified bytes is exactly what the network needs (§9.6).
	NoSeed bool
	// Public listens on every interface and enables discovery (DHT, PEX, uTP,
	// IPv6) plus router port mapping, which is what a real swarm needs. Without
	// it the peer stays on loopback with discovery off, which is what tests and
	// offline runs need: a transfer must never depend on the network around the
	// machine.
	Public bool
	// Limits bounds what this peer may consume. Zero fields mean the library's
	// defaults, which are unlimited: a laptop seeding a small repository should not
	// have to think about it, and a service sets them once.
	Limits Limits
	// Storage replaces the peer's default data-directory storage when set: the
	// daemon transfer engine routes each torrent to the directory that owns its
	// bytes (plan/daemon.md §4). Zero value keeps the plain per-directory
	// storage every direct-mode caller uses.
	Storage storage.ClientImpl
}

// Peer is one torrent client on one data directory. Unlike a throwaway download
// client it is a hybrid: it uploads every torrent it holds while it downloads
// the ones it still needs, which is what makes a verified cache servable and the
// network self-sustaining (plan.md §9.6, G10 item 4).
type Peer struct {
	client  *torrent.Client
	dataDir string
	addrs   []string

	mu     sync.Mutex
	hashes []string
	byHash map[string]*torrent.Torrent

	closeOnce sync.Once

	externalOnce      sync.Once
	externalAddrValue string
}

// OpenPeer starts a hybrid peer. The socket is opened before anything else so a
// caller can read the port it got and announce it.
func OpenPeer(cfg PeerConfig) (*Peer, error) {
	clientCfg := LoopbackConfig(cfg.DataDir, cfg.ListenAddr)
	if cfg.Public {
		clientCfg = PublicConfig(cfg.DataDir, cfg.ListenAddr)
	}
	clientCfg.Seed = !cfg.NoSeed
	cfg.Limits.Apply(clientCfg)
	if cfg.Storage != nil {
		clientCfg.DefaultStorage = cfg.Storage
	}
	client, err := torrent.NewClient(clientCfg)
	if err != nil {
		return nil, fmt.Errorf("start torrent peer: %w", err)
	}
	peer := &Peer{
		client:  client,
		dataDir: cfg.DataDir,
		addrs:   listenAddrs(client),
		byHash:  make(map[string]*torrent.Torrent),
	}
	if len(peer.addrs) == 0 {
		partErr := peer.Close()
		return nil, fmt.Errorf("torrent peer is not listening on any address: %v", partErr)
	}
	return peer, nil
}

// Addrs returns the addresses the peer is listening on. With a wildcard bind these
// are unspecified addresses; announceAddrs is what other machines should be told.
func (p *Peer) Addrs() []string { return append([]string(nil), p.addrs...) }

// DataDir returns the directory this peer holds its files in.
func (p *Peer) DataDir() string { return p.dataDir }

// Port returns the dialable port announcements must carry.
func (p *Peer) Port() (int, error) {
	if len(p.addrs) == 0 {
		return 0, errors.New("torrent peer is not listening")
	}
	_, port, err := net.SplitHostPort(p.addrs[0])
	if err != nil {
		return 0, fmt.Errorf("parse peer address %q: %w", p.addrs[0], err)
	}
	value, err := strconv.Atoi(port)
	if err != nil {
		return 0, fmt.Errorf("parse peer port %q: %w", port, err)
	}
	return value, nil
}

// Hashes returns every info-hash this peer holds, in registration order.
func (p *Peer) Hashes() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.hashes...)
}

// Uploaded reports the payload bytes this peer has sent for one info-hash. It is
// the only honest way to say a peer contributed to a transfer.
func (p *Peer) Uploaded(infoHash string) int64 {
	t := p.torrentFor(infoHash)
	if t == nil {
		return 0
	}
	stats := t.Stats()
	return stats.BytesWrittenData.Int64()
}

// Downloaded reports the payload bytes this peer has received for one info-hash.
func (p *Peer) Downloaded(infoHash string) int64 {
	t := p.torrentFor(infoHash)
	if t == nil {
		return 0
	}
	stats := t.Stats()
	return stats.BytesReadData.Int64()
}

// ActivePeers reports how many peer connections this torrent holds right now. It exists
// so a test can observe that a configured peer cap is actually enforced: the cap has no
// other externally visible effect.
func (p *Peer) ActivePeers(infoHash string) int {
	t := p.torrentFor(infoHash)
	if t == nil {
		return 0
	}
	return t.Stats().ActivePeers
}

// torrentFor looks up a registered torrent by info-hash.
func (p *Peer) torrentFor(infoHash string) *torrent.Torrent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byHash[infoHash]
}

// Hold registers a torrent whose bytes this peer has and verifies them against
// the metainfo before serving: a peer that serves bytes it has not checked would
// hand out corruption under a content address.
func (p *Peer) Hold(ctx context.Context, miBytes []byte) (artifact.Info, error) {
	return p.HoldIn(ctx, p.dataDir, miBytes)
}

// HoldIn is Hold for bytes that live outside the peer's own data directory,
// which is how the transfer engine seeds a repository in place from the
// directory that owns it (plan/daemon.md §4).
func (p *Peer) HoldIn(ctx context.Context, dir string, miBytes []byte) (artifact.Info, error) {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, err
	}
	if _, _, err := fsx.HashFile(filepath.Join(dir, info.Name)); err != nil {
		return artifact.Info{}, fmt.Errorf("hold data for %s: %w", info.Name, err)
	}
	t, err := p.register(miBytes, info)
	if err != nil {
		return artifact.Info{}, err
	}
	if err := t.VerifyDataContext(ctx); err != nil {
		return artifact.Info{}, fmt.Errorf("verify held data for %s: %w", info.Name, err)
	}
	return info, nil
}

// Drop forgets one torrent: the peer stops serving it and stops tracking it,
// without touching the files on disk. It is how the transfer engine retires a
// seed whose last registration went away. It reports whether the peer held it.
func (p *Peer) Drop(infoHash string) bool {
	p.mu.Lock()
	t := p.byHash[infoHash]
	if t == nil {
		p.mu.Unlock()
		return false
	}
	delete(p.byHash, infoHash)
	for i, h := range p.hashes {
		if h == infoHash {
			p.hashes = append(p.hashes[:i], p.hashes[i+1:]...)
			break
		}
	}
	p.mu.Unlock()
	t.Drop()
	return true
}

// register adds metainfo to the client and remembers the torrent.
func (p *Peer) register(miBytes []byte, info artifact.Info) (*torrent.Torrent, error) {
	if existing := p.torrentFor(info.InfoHash); existing != nil {
		return existing, nil
	}
	mi, err := metainfo.Load(bytes.NewReader(miBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: decode metainfo: %v", artifact.ErrUnsafeMetainfo, err)
	}
	t, err := p.client.AddTorrent(mi)
	if err != nil {
		return nil, fmt.Errorf("add torrent %s: %w", info.Name, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.byHash[info.InfoHash]; !ok {
		p.byHash[info.InfoHash] = t
		p.hashes = append(p.hashes, info.InfoHash)
	}
	return t, nil
}

// FetchSpec describes one transfer on a peer.
type FetchSpec struct {
	// InfoHash is the torrent to fetch. Empty means it comes from Metainfo.
	InfoHash string
	// Metainfo registers the torrent exactly; empty means the info dict must be
	// exchanged with a peer first (BEP-9), which is the magnet/DHT case.
	Metainfo []byte
	// Peers are explicit addresses. They are dialled immediately and stay in the
	// set; a pointer or magnet that carries peers therefore works with no
	// discovery at all (§9.6).
	Peers []string
	// Discover is polled while the transfer runs, so "no peers yet" waits for
	// discovery instead of failing. Its errors are reported and retried: a
	// lookup that finds nobody is a reason to ask again, not a fatal one.
	Discover func(ctx context.Context) ([]string, error)
	// WantSHA256 is the digest the downloaded file must match.
	WantSHA256 string
	// OnDone observes a torrent that is complete and verified, which is when a
	// node may honestly announce it.
	OnDone func(info artifact.Info)
	// Warn receives discovery complaints; nil discards them.
	Warn func(string)
	// Timeout bounds the transfer when ctx has no deadline.
	Timeout time.Duration
	// DataDir is where this torrent's bytes live when that is not the peer's
	// own data directory. The daemon transfer engine routes storage per
	// info-hash and sets it so verification hashes the bytes the peer actually
	// serves; direct-mode callers leave it empty.
	DataDir string
}

// Fetch downloads one torrent on this peer, keeping it seeded afterwards. The
// peer stays open, so the next transfer reuses the same connections, the same
// socket and the same port that was announced.
func (p *Peer) Fetch(ctx context.Context, spec FetchSpec) (string, error) {
	info, peers, err := prepareFetch(spec)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(spec.Timeout))
	defer cancel()
	t, err := p.attach(ctx, spec, info)
	if err != nil {
		return "", err
	}
	t.AddPeers(p.dropSelf(peers))
	watch := startDiscovery(ctx, t, spec, p.dropSelf(peers))
	defer watch.stop()
	label := labelFor(spec, info)
	if err := waitForInfo(ctx, t, label); err != nil {
		return "", watch.explain(err)
	}
	t.DownloadAll()
	if err := waitForComplete(ctx, t, label); err != nil {
		return "", watch.explain(err)
	}
	complete, err := infoFromTorrent(t)
	if err != nil {
		return "", err
	}
	verifyDir := p.dataDir
	if spec.DataDir != "" {
		verifyDir = spec.DataDir
	}
	path, err := verifyArtifact(verifyDir, complete, spec.WantSHA256)
	if err != nil {
		return "", err
	}
	p.track(complete, t)
	if spec.OnDone != nil {
		spec.OnDone(complete)
	}
	return path, nil
}

// attach registers the torrent to fetch, either from exact metainfo or by
// info-hash alone when the info dict still has to be exchanged.
func (p *Peer) attach(ctx context.Context, spec FetchSpec, info artifact.Info) (*torrent.Torrent, error) {
	if len(spec.Metainfo) > 0 {
		return p.register(spec.Metainfo, info)
	}
	hash, err := ParseInfoHash(spec.InfoHash)
	if err != nil {
		return nil, err
	}
	t, _ := p.client.AddTorrentOpt(torrent.AddTorrentOpts{InfoHash: hash})
	if t == nil {
		return nil, fmt.Errorf("add torrent %s to peer", spec.InfoHash)
	}
	_ = ctx
	return t, nil
}

// track records a torrent the peer now holds, so it can be served, announced and
// counted like any other. A torrent whose metadata arrived mid-transfer is
// registered here rather than in register().
func (p *Peer) track(info artifact.Info, t *torrent.Torrent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.byHash[info.InfoHash]; ok {
		return
	}
	p.byHash[info.InfoHash] = t
	p.hashes = append(p.hashes, info.InfoHash)
}

// Metadata performs the BEP-9 exchange for one torrent and returns the exact
// metainfo bytes, without downloading the content.
func (p *Peer) Metadata(ctx context.Context, spec FetchSpec) (artifact.Info, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(spec.Timeout))
	defer cancel()
	t, err := p.attach(ctx, spec, artifact.Info{InfoHash: spec.InfoHash})
	if err != nil {
		return artifact.Info{}, nil, err
	}
	peers, err := validatePeers(spec)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	t.AddPeers(p.dropSelf(peers))
	watch := startDiscovery(ctx, t, spec, p.dropSelf(peers))
	defer watch.stop()
	if err := waitForInfo(ctx, t, spec.InfoHash); err != nil {
		return artifact.Info{}, nil, watch.explain(err)
	}
	miBytes, err := encodeMetainfo(t)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	if info.InfoHash != spec.InfoHash {
		return artifact.Info{}, nil, fmt.Errorf("%w: peer supplied metadata for %s, want %s",
			artifact.ErrUnsafeMetainfo, info.InfoHash, spec.InfoHash)
	}
	p.track(info, t)
	return info, miBytes, nil
}

// FetchByInfoHash fetches a torrent the caller knows only by info-hash: BEP-9
// metadata first, then the bytes, both on this peer.
func (p *Peer) FetchByInfoHash(ctx context.Context, spec FetchSpec) (artifact.Info, []byte, string, error) {
	info, miBytes, err := p.Metadata(ctx, spec)
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	spec.Metainfo = miBytes
	spec.InfoHash = info.InfoHash
	path, err := p.Fetch(ctx, spec)
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	return info, miBytes, path, nil
}

// Close stops serving and releases the client. It is safe to call twice.
func (p *Peer) Close() error {
	var err error
	p.closeOnce.Do(func() {
		errs := p.client.Close()
		if len(errs) > 0 {
			err = fmt.Errorf("close torrent peer: %v", errs)
		}
	})
	return err
}

// prepareFetch validates a spec before any network work.
func prepareFetch(spec FetchSpec) (artifact.Info, []torrent.PeerInfo, error) {
	info, err := parseSpecMetainfo(spec)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	peers, err := validatePeers(spec)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	return info, peers, nil
}

// parseSpecMetainfo validates the identity part of a spec: exact metainfo when
// the caller has it, a well-formed info-hash otherwise.
func parseSpecMetainfo(spec FetchSpec) (artifact.Info, error) {
	if len(spec.Metainfo) == 0 {
		if _, err := ParseInfoHash(spec.InfoHash); err != nil {
			return artifact.Info{}, err
		}
		return artifact.Info{InfoHash: spec.InfoHash}, nil
	}
	info, err := artifact.Parse(spec.Metainfo)
	if err != nil {
		return artifact.Info{}, err
	}
	if spec.InfoHash != "" && spec.InfoHash != info.InfoHash {
		return artifact.Info{}, fmt.Errorf("%w: metainfo is %s, spec says %s",
			artifact.ErrUnsafeMetainfo, info.InfoHash, spec.InfoHash)
	}
	return info, nil
}

// validatePeers turns a spec into a dialable peer list. An empty list is only
// acceptable when discovery is configured, because that is the "nobody yet, keep
// asking" mode (G10 item 2); without a discovery source it is a caller error and
// says so with the remedy instead of waiting for a peer that cannot arrive.
func validatePeers(spec FetchSpec) ([]torrent.PeerInfo, error) {
	// Drop addresses that are this node: a hint, a DHT answer or a PEX message can all carry
	// our own address back, and dialling it only produces sockets that never connect.
	peers, err := peerInfos(spec.Peers)
	if err != nil {
		return nil, err
	}
	if len(peers) == 0 && spec.Discover == nil {
		return nil, fmt.Errorf("%w: no peers supplied for %s and no discovery source; "+
			"pass an explicit peer address, a magnet with x.pe, or enable discovery",
			ErrNoPeers, labelFor(spec, artifact.Info{}))
	}
	return peers, nil
}

// dropSelf removes candidates that name this node. A peer hint, a DHT answer or a PEX
// message can all carry our own address back, and dialling it only produces sockets that
// never connect: a home router rarely routes a host to its own external address.
func (p *Peer) dropSelf(peers []torrent.PeerInfo) []torrent.PeerInfo {
	if len(peers) == 0 || len(p.addrs) == 0 {
		return peers
	}
	own := make(map[string]struct{}, len(p.addrs))
	for _, addr := range p.addrs {
		if normalized, err := PeerAddr(addr); err == nil {
			own[normalized] = struct{}{}
		}
	}
	if len(own) == 0 {
		return peers
	}
	kept := make([]torrent.PeerInfo, 0, len(peers))
	for _, info := range peers {
		if _, isSelf := own[info.Addr.String()]; isSelf {
			continue
		}
		kept = append(kept, info)
	}
	return kept
}

// labelFor names a transfer in errors before its metadata is known.
func labelFor(spec FetchSpec, info artifact.Info) string {
	if info.Name != "" {
		return info.Name
	}
	if spec.InfoHash != "" {
		return spec.InfoHash
	}
	return "torrent"
}

// verifyArtifact checks downloaded bytes against the metainfo and the digest the
// caller holds. The digest is what a signed snapshot names, so it is checked
// before anything downstream trusts the file.
func verifyArtifact(dataDir string, info artifact.Info, wantSHA256 string) (string, error) {
	path := filepath.Join(dataDir, info.Name)
	digest, size, err := fsx.HashFile(path)
	if err != nil {
		return "", fmt.Errorf("hash downloaded artifact %s: %w", info.Name, err)
	}
	if size != info.Length {
		return "", fmt.Errorf("%w: %s is %d bytes, metainfo says %d", ErrArtifactMismatch, info.Name, size, info.Length)
	}
	if wantSHA256 != "" && digest != wantSHA256 {
		return "", fmt.Errorf("%w: %s has sha256 %s, signed snapshot says %s",
			ErrArtifactMismatch, info.Name, digest, wantSHA256)
	}
	return path, nil
}

// infoFromTorrent reads the validated view of a completed torrent.
func infoFromTorrent(t *torrent.Torrent) (artifact.Info, error) {
	miBytes, err := encodeMetainfo(t)
	if err != nil {
		return artifact.Info{}, err
	}
	return artifact.Parse(miBytes)
}
