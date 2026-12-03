// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package torrentx runs got's torrent clients: a hybrid peer that downloads and
// serves at the same time (plan.md §9.6), a seeder built on it, and the
// deterministic loopback configuration every test depends on.
//
// Every client here is deliberately offline by itself — no DHT, no trackers, no
// PEX, no uTP, no IPv6, explicit peers only. Discovery is `internal/swarm`'s job
// and hands validated addresses in, which keeps "who to talk to" and "how to
// transfer" separable and testable in isolation.
package torrentx

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"

	"github.com/pijalu/gittorent/internal/logx"
)

// DefaultTimeout bounds a single transfer when the caller does not
// supply a context deadline.
const DefaultTimeout = 2 * time.Minute

var (
	// ErrDownloadTimeout reports an artifact that did not fully arrive.
	ErrDownloadTimeout = errors.New("timed out transferring artifact")
	// ErrArtifactMismatch reports downloaded bytes that are not the signed ones.
	ErrArtifactMismatch = errors.New("downloaded artifact does not match the expected digest")
)

// DirStorage is the storage every got peer uses for one directory: the
// library's file storage over plain final files, with piece completion kept in
// process memory. A got artifact is a single-file torrent whose bytes are
// hashed against the metainfo before they are served, so completion is
// re-established from the actual bytes every time a torrent is opened — no
// per-directory state file, and therefore none of the cross-process locking
// (the library's default sqlite piece-completion database) between a live
// publisher and the daemon that takes its seed over (plan/daemon.md §4).
// Part files are off, so the layout stays exactly what publish staged: <name>
// and its <name>.torrent beside it, both human-editable.
func DirStorage(dir string) storage.ClientImplCloser {
	return storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   dir,
		PieceCompletion: storage.NewMapPieceCompletion(),
		UsePartFiles:    g.Some(false),
		// Classic file IO, not the library's mmap default: got seeds bytes in
		// directories it does not own exclusively — a publisher can restage,
		// a coordinated prune deletes and rewrites — and the library says a
		// mapped file must not be replaced or truncated underneath the
		// mapping (that faults the process instead of erroring). Classic IO
		// also keeps no handle between reads, so a seeding torrent never
		// pins a pack on Windows for longer than a read takes.
		DisableMmap: true,
		Logger:      logx.Slogger(),
	})
}

// LoopbackConfig returns a client configuration that never leaves the host and
// never talks to a tracker, DHT node, PEX peer, or uTP socket. Tests use it so a
// transfer cannot depend on the network around the machine.
func LoopbackConfig(dataDir, listenAddr string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.DefaultStorage = DirStorage(dataDir)
	cfg.ListenHost = torrent.LoopbackListenHost
	cfg.ListenPort = 0
	cfg.NoDHT = true
	cfg.DisableTrackers = true
	cfg.DisablePEX = true
	cfg.DisableUTP = true
	cfg.DisableIPv6 = true
	cfg.DisableWebtorrent = true
	cfg.DisableWebseeds = true
	cfg.NoDefaultPortForwarding = true
	// The library narrates piece bookkeeping and peer churn at warning level, even on runs
	// that succeed; see internal/logx for why that is off unless asked for.
	cfg.Slogger = logx.Slogger()
	if listenAddr != "" {
		cfg.SetListenAddr(listenAddr)
	}
	return cfg
}

// PublicConfig returns the configuration a real swarm runs on: the socket listens
// on every interface so other machines can dial in, and peer discovery is enabled
// (DHT, PEX, uTP, IPv6) because that is the only way to find peers without being
// handed their addresses. Tracker announcing is enabled at this low-level API:
// a torrent with no configured or metainfo trackers announces to nothing; one
// that names trackers (BEP 12) announces to them, which
// is the ordinary BitTorrent contract. Explicit --no-announce sets
// PeerConfig.NoAnnounce and turns even that off.
//
// Port forwarding is left to the library, which asks the router over UPnP/NAT-PMP
// for the same port it listens on. A user behind a home router therefore seeds
// without touching the router; when the request fails, transfers still work for
// anyone who can reach the address that is announced.
func PublicConfig(dataDir, listenAddr string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.DefaultStorage = DirStorage(dataDir)
	cfg.ListenHost = func(string) string { return "" } // all interfaces
	cfg.ListenPort = 0
	// Webseeds stay off: this protocol has none, so honouring a ws hint would
	// promise a fetch path got does not implement.
	cfg.DisableWebseeds = true
	cfg.DisableWebtorrent = true
	cfg.NoDefaultPortForwarding = false
	// One discovery owner: internal/dhtx resolves repository names and hands peer lists in,
	// and the torrent client's own DHT duplicated that work — it also rediscovered this
	// node's announced address and dialled it, which a home router cannot hairpin. PEX stays
	// on, because swapping connected peers is how a swarm spreads addresses we did not have
	// to look up ourselves.
	cfg.NoDHT = true
	cfg.Slogger = logx.Slogger()
	if listenAddr != "" {
		cfg.SetListenAddr(listenAddr)
		if bindsAnIPv4Literal(listenAddr) {
			// An explicit IPv4 host names no IPv6 socket, and asking the library to
			// listen on both would refuse to start at all with "no suitable address
			// found". One bound host means one address family.
			cfg.DisableIPv6 = true
		}
	}
	return cfg
}

// bindsAnIPv4Literal reports whether a listen address pins an IPv4 address, as
// opposed to a wildcard bind or a DNS name, which work for either family.
func bindsAnIPv4Literal(listenAddr string) bool {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() != nil
}

// Seeder publishes staged artifacts to explicit peers until it is closed. It is a
// Peer holding a fixed set of torrents, so one client serves every torrent of a
// publication (chunks plus snapshot) from a single address.
type Seeder struct {
	peer        *Peer
	names       []string
	listenHost  string
	announcedAt []string
}

// listenHostOf returns the host part of a listen address, or "" when it binds every
// interface: only an explicit host tells the publication what to announce verbatim.
func listenHostOf(listenAddr string) string {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		return ""
	}
	return host
}

// Seed starts seeding the files described by metainfos, which must already live
// at dataDir/<torrent name>. Every metainfo is validated and its data verified
// before it is served, so a caller cannot seed an unsafe or corrupt descriptor.
func Seed(ctx context.Context, dataDir, listenAddr string, metainfos ...[]byte) (*Seeder, error) {
	return SeedWithLimits(ctx, dataDir, listenAddr, Limits{}, nil, false, false, metainfos...)
}

// SeedWithLimits is Seed under explicit resource bounds. A seeder someone leaves running
// needs to be able to say how much of the host it may use, so the limits travel with the
// call rather than through package state. trackers are announce URL tiers merged into
// every torrent the seeder mounts; empty keeps it trackerless. noAnnounce is the
// --no-announce switch: it silences tracker announcing even when the mounted
// metainfos name trackers (plan/tracker.md §3).
func SeedWithLimits(ctx context.Context, dataDir, listenAddr string, limits Limits,
	trackers [][]string, noTrackers, noAnnounce bool, metainfos ...[]byte) (*Seeder, error) {
	if len(metainfos) == 0 {
		return nil, errors.New("seed: no metainfo supplied")
	}
	peer, err := OpenPeer(PeerConfig{DataDir: dataDir, ListenAddr: listenAddr, Public: true, Limits: limits,
		Trackers: trackers, NoTrackers: noTrackers, NoAnnounce: noAnnounce})
	if err != nil {
		return nil, err
	}
	seeder := &Seeder{peer: peer, listenHost: listenHostOf(listenAddr)}
	for _, miBytes := range metainfos {
		info, err := peer.Hold(ctx, miBytes)
		if err != nil {
			_ = peer.Close()
			return nil, err
		}
		seeder.names = append(seeder.names, info.Name)
	}
	return seeder, nil
}

// Addrs returns the addresses a consumer can dial, not the addresses the socket is
// bound to: a wildcard bind produces `0.0.0.0:port`, which names no machine and must
// never reach a pointer or a magnet link.
func (s *Seeder) Addrs() []string {
	if s.announcedAt == nil {
		s.announcedAt = s.peer.announceAddrs(s.listenHost)
	}
	return append([]string(nil), s.announcedAt...)
}

// Port returns the dialable port announcements must carry.
func (s *Seeder) Port() (int, error) { return s.peer.Port() }

// InfoHash returns the first seeded artifact's v1 info-hash in lowercase hex.
func (s *Seeder) InfoHash() string {
	hashes := s.peer.Hashes()
	if len(hashes) == 0 {
		return ""
	}
	return hashes[0]
}

// SeededInfoHashes returns every seeded info-hash in publication order.
func (s *Seeder) SeededInfoHashes() []string { return s.peer.Hashes() }

// Hashes is SeededInfoHashes under the name a reporting caller uses, so a seeder
// and a cache server are interchangeable where counters are printed.
func (s *Seeder) Hashes() []string { return s.peer.Hashes() }

// Uploaded reports the payload bytes this seeder has sent for one info-hash.
func (s *Seeder) Uploaded(infoHash string) int64 { return s.peer.Uploaded(infoHash) }

// ActivePeers reports how many peer connections one seeded torrent holds right now.
func (s *Seeder) ActivePeers(infoHash string) int { return s.peer.ActivePeers(infoHash) }

// TrackerAnnouncing is the peer gauge under the seeder's name: how many of the
// mounted torrents carry announce URLs after the configured tiers merged in.
func (s *Seeder) TrackerAnnouncing() int64 { return s.peer.TrackerAnnouncing() }

// Name returns the first seeded artifact's file name.
func (s *Seeder) Name() string {
	if len(s.names) == 0 {
		return ""
	}
	return s.names[0]
}

// Close stops seeding and releases the client's sockets and files. It is safe to
// call more than once, so callers can stop serving early in a test or on a
// signal and still defer it.
func (s *Seeder) Close() {
	if err := s.peer.Close(); err != nil {
		reportClose(err)
	}
}

// reportClose records a failed client close without failing a caller that is
// already shutting down.
func reportClose(err error) {
	log.Printf("torrentx: %v", err)
}

// DownloadSpec describes one artifact transfer by exact metainfo.
type DownloadSpec struct {
	// DataDir receives the artifact file.
	DataDir string
	// Metainfo is the exact bencoded torrent bytes from the signed snapshot.
	Metainfo []byte
	// Peers are explicit "host:port" addresses; swarm discovery is disabled.
	Peers []string
	// Trackers are announce tiers the locator carried (magnet tr=), merged
	// into the transfer torrent as availability hints.
	Trackers [][]string
	// NoTrackers suppresses configured, locator, and metainfo announce URLs.
	NoTrackers bool
	// WantSHA256 is the digest the downloaded file must match.
	WantSHA256 string
	// Timeout bounds the transfer when ctx has no deadline.
	Timeout time.Duration
}

// Download fetches one artifact with a throwaway client and verifies its digest
// before returning the local path. It is the one-shot form; a client that should
// keep serving what it fetched uses Peer directly.
func Download(ctx context.Context, spec DownloadSpec) (string, error) {
	peer, err := OpenPeer(PeerConfig{DataDir: spec.DataDir, NoSeed: true, Trackers: spec.Trackers, NoTrackers: spec.NoTrackers})
	if err != nil {
		return "", err
	}
	defer func() { _ = peer.Close() }()
	return peer.Fetch(ctx, FetchSpec{
		Metainfo:   spec.Metainfo,
		Peers:      spec.Peers,
		Trackers:   spec.Trackers,
		WantSHA256: spec.WantSHA256,
		Timeout:    spec.Timeout,
	})
}

// timeoutOr bounds a transfer when the caller supplied no deadline.
func timeoutOr(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return DefaultTimeout
}

// waitForInfo waits for the info dict, which a magnet or info-hash transfer must
// exchange before any bytes can be requested.
func waitForInfo(ctx context.Context, t *torrent.Torrent, name string) error {
	select {
	case <-t.GotInfo():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: waiting for metainfo of %s: %v", ErrDownloadTimeout, name, ctx.Err())
	}
}

// waitForComplete waits for every piece the torrent describes.
func waitForComplete(ctx context.Context, t *torrent.Torrent, name string) error {
	select {
	case <-t.Complete().On():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %s: %v", ErrDownloadTimeout, name, ctx.Err())
	}
}

// listenAddrs collects the addresses the client is listening on. With a wildcard
// bind these are unspecified addresses, which is why announcing them is a separate
// question: see announceAddrs.
func listenAddrs(client *torrent.Client) []string {
	var addrs []string
	for _, addr := range client.ListenAddrs() {
		addrs = append(addrs, addr.String())
	}
	return addrs
}

// peerInfos turns validated addresses into torrent peer infos.
func peerInfos(addrs []string) ([]torrent.PeerInfo, error) {
	infos := make([]torrent.PeerInfo, 0, len(addrs))
	for _, addr := range addrs {
		resolved, err := PeerAddr(addr)
		if err != nil {
			return nil, err
		}
		infos = append(infos, torrent.PeerInfo{Addr: torrent.StringAddr(resolved), Trusted: true})
	}
	return infos, nil
}

// PeerAddr validates a peer address: any host another machine can be reached at,
// which is the whole point of a distributed swarm. A DNS name is accepted as well
// as an IP literal, because that is what people share.
//
// Wildcard addresses and port 0 are refused: they name no peer, so dialling them
// can only time out. Everything else is the caller's business — a hint is a hint,
// and the bytes it leads to are still verified.
func PeerAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("peer address %q: %w", addr, err)
	}
	if host == "" {
		return "", fmt.Errorf("peer address %q has no host", addr)
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.IsMulticast()) {
		return "", fmt.Errorf("peer address %q is not dialable: %s names no single host", addr, host)
	}
	if port == "" || port == "0" {
		return "", fmt.Errorf("peer address %q has no dialable port", addr)
	}
	value, err := strconv.Atoi(port)
	if err != nil || value < 1 || value > 65535 {
		return "", fmt.Errorf("peer address %q has a malformed port %q", addr, port)
	}
	return net.JoinHostPort(host, port), nil
}
