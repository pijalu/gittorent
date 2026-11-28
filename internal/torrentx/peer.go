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
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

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
	// ListenAddr is the TCP listen address; empty means a random loopback port.
	ListenAddr string
	// NoSeed keeps the peer from uploading. A swarm peer seeds, because a node
	// that verified bytes is exactly what the network needs (§9.6).
	NoSeed bool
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
}

// OpenPeer starts a hybrid peer. The socket is opened before anything else so a
// caller can read the port it got and announce it.
func OpenPeer(cfg PeerConfig) (*Peer, error) {
	clientCfg := LoopbackConfig(cfg.DataDir, cfg.ListenAddr)
	clientCfg.Seed = !cfg.NoSeed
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
		return nil, fmt.Errorf("torrent peer is not listening on any loopback address: %v", partErr)
	}
	return peer, nil
}

// Addrs returns the listening addresses peers can dial.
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
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, err
	}
	if _, _, err := fsx.HashFile(filepath.Join(p.dataDir, info.Name)); err != nil {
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
	t.AddPeers(peers)
	watch := startDiscovery(ctx, t, spec)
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
	path, err := verifyArtifact(p.dataDir, complete, spec.WantSHA256)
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
	t.AddPeers(peers)
	watch := startDiscovery(ctx, t, spec)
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

// discovery is the peer-refresh loop a running transfer runs: it asks the
// discovery function for addresses and adds the ones the transfer does not have
// yet, until the transfer ends. It exists so "nobody yet" is a wait rather than
// an error (G10 item 2).
type discovery struct {
	done   chan struct{}
	cancel context.CancelFunc
	added  bool
	mu     sync.Mutex
}

// startDiscovery runs the refresh loop. Without a Discover function the explicit
// peer list is all there is and the loop does nothing.
func startDiscovery(ctx context.Context, t *torrent.Torrent, spec FetchSpec) *discovery {
	d := &discovery{done: make(chan struct{})}
	if spec.Discover == nil {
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

// poll asks discovery once and dials whatever is new.
func (d *discovery) poll(ctx context.Context, t *torrent.Torrent, spec FetchSpec, known map[string]struct{}) {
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
