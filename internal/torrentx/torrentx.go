// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package torrentx seeds and downloads got artifacts with an anacrolix/torrent
// client configured for deterministic loopback operation: no DHT, no trackers,
// no PEX, no uTP, no IPv6, explicit peers only. Public-swarm differences are a
// separate concern (DHT milestone); everything here is testable offline.
package torrentx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
)

// DefaultTimeout bounds a single loopback transfer when the caller does not
// supply a context deadline.
const DefaultTimeout = 2 * time.Minute

var (
	// ErrDownloadTimeout reports an artifact that did not fully arrive.
	ErrDownloadTimeout = errors.New("timed out transferring artifact")
	// ErrArtifactMismatch reports downloaded bytes that are not the signed ones.
	ErrArtifactMismatch = errors.New("downloaded artifact does not match the expected digest")
)

// LoopbackConfig returns a client configuration that never leaves the host and
// never talks to a tracker, DHT node, PEX peer, or uTP socket.
func LoopbackConfig(dataDir, listenAddr string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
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
	if listenAddr != "" {
		cfg.SetListenAddr(listenAddr)
	}
	return cfg
}

// Seeder publishes one staged artifact to explicit peers until it is closed.
type Seeder struct {
	client   *torrent.Client
	name     string
	infoHash string
	addrs    []string
}

// Seed starts seeding the file described by miBytes, whose bytes must already
// live at dataDir/<torrent name>. The metainfo is validated first, so a caller
// cannot seed an unsafe descriptor.
func Seed(ctx context.Context, dataDir, listenAddr string, miBytes []byte) (*Seeder, error) {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return nil, err
	}
	if _, _, err := fsx.HashFile(filepath.Join(dataDir, info.Name)); err != nil {
		return nil, fmt.Errorf("seed data for %s: %w", info.Name, err)
	}
	cfg := LoopbackConfig(dataDir, listenAddr)
	cfg.Seed = true
	client, err := torrent.NewClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("start seeding client: %w", err)
	}
	t, err := addMetainfo(client, miBytes)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("add torrent to seeding client: %w", err)
	}
	if err := t.VerifyDataContext(ctx); err != nil {
		client.Close()
		return nil, fmt.Errorf("verify seed data for %s: %w", info.Name, err)
	}
	s := &Seeder{client: client, name: info.Name, infoHash: info.InfoHash}
	for _, addr := range client.ListenAddrs() {
		s.addrs = append(s.addrs, addr.String())
	}
	if len(s.addrs) == 0 {
		client.Close()
		return nil, errors.New("seeding client is not listening on any loopback address")
	}
	return s, nil
}

// Addrs returns the listening addresses peers can dial.
func (s *Seeder) Addrs() []string { return append([]string(nil), s.addrs...) }

// InfoHash returns the seeded artifact's v1 info-hash in lowercase hex.
func (s *Seeder) InfoHash() string { return s.infoHash }

// Name returns the seeded artifact's file name.
func (s *Seeder) Name() string { return s.name }

// Close stops seeding and releases the client's sockets and files.
func (s *Seeder) Close() {
	if errs := s.client.Close(); len(errs) > 0 {
		log.Printf("torrentx: closing seeder: %v", errs)
	}
}

// DownloadSpec describes one artifact transfer.
type DownloadSpec struct {
	// DataDir receives the artifact file.
	DataDir string
	// Metainfo is the exact bencoded torrent bytes from the signed snapshot.
	Metainfo []byte
	// Peers are explicit "host:port" addresses; swarm discovery is disabled.
	Peers []string
	// WantSHA256 is the digest the downloaded file must match.
	WantSHA256 string
	// Timeout bounds the transfer when ctx has no deadline.
	Timeout time.Duration
}

// Download fetches one artifact from explicit peers and verifies its digest
// before returning the local path.
func Download(ctx context.Context, spec DownloadSpec) (string, error) {
	info, peers, err := prepareDownload(spec)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(spec.Timeout))
	defer cancel()
	if err := transfer(ctx, spec, info, peers); err != nil {
		return "", err
	}
	return verifyDownload(spec, info)
}

// prepareDownload validates the metainfo and peer list before any network work.
func prepareDownload(spec DownloadSpec) (artifact.Info, []torrent.PeerInfo, error) {
	info, err := artifact.Parse(spec.Metainfo)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	if len(spec.Peers) == 0 {
		return artifact.Info{}, nil, fmt.Errorf("download %s: no peers supplied", info.Name)
	}
	peers, err := peerInfos(spec.Peers)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	return info, peers, nil
}

func timeoutOr(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return DefaultTimeout
}

// transfer runs the client that fetches the artifact into spec.DataDir.
func transfer(ctx context.Context, spec DownloadSpec, info artifact.Info, peers []torrent.PeerInfo) error {
	client, err := torrent.NewClient(LoopbackConfig(spec.DataDir, ""))
	if err != nil {
		return fmt.Errorf("start download client: %w", err)
	}
	defer func() { _ = client.Close() }()

	t, err := addMetainfo(client, spec.Metainfo)
	if err != nil {
		return fmt.Errorf("add torrent to download client: %w", err)
	}
	t.AddPeers(peers)
	if err := waitForInfo(ctx, t, info.Name); err != nil {
		return err
	}
	t.DownloadAll()
	return waitForComplete(ctx, t, info.Name)
}

// verifyDownload checks the downloaded bytes against the signed size and digest.
func verifyDownload(spec DownloadSpec, info artifact.Info) (string, error) {
	path := filepath.Join(spec.DataDir, info.Name)
	digest, size, err := fsx.HashFile(path)
	if err != nil {
		return "", fmt.Errorf("hash downloaded artifact %s: %w", info.Name, err)
	}
	if size != info.Length {
		return "", fmt.Errorf("%w: %s is %d bytes, signed snapshot says %d", ErrArtifactMismatch, info.Name, size, info.Length)
	}
	if spec.WantSHA256 != "" && digest != spec.WantSHA256 {
		return "", fmt.Errorf("%w: %s has sha256 %s, signed snapshot says %s",
			ErrArtifactMismatch, info.Name, digest, spec.WantSHA256)
	}
	return path, nil
}

// addMetainfo hands already-validated metainfo bytes to the client.
func addMetainfo(client *torrent.Client, miBytes []byte) (*torrent.Torrent, error) {
	mi, err := metainfo.Load(bytes.NewReader(miBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: decode metainfo: %v", artifact.ErrUnsafeMetainfo, err)
	}
	return client.AddTorrent(mi)
}

func waitForInfo(ctx context.Context, t *torrent.Torrent, name string) error {
	select {
	case <-t.GotInfo():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: waiting for metainfo of %s: %v", ErrDownloadTimeout, name, ctx.Err())
	}
}

func waitForComplete(ctx context.Context, t *torrent.Torrent, name string) error {
	select {
	case <-t.Complete().On():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %s: %v", ErrDownloadTimeout, name, ctx.Err())
	}
}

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

// PeerAddr validates an explicit peer address. Only loopback addresses are
// accepted: this build has no swarm discovery, so a non-loopback peer is a
// configuration error rather than a leak.
func PeerAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("peer address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", fmt.Errorf("peer address %q is not an IP literal", addr)
	}
	if !ip.IsLoopback() {
		return "", fmt.Errorf("peer address %q is not loopback; this build only dials loopback peers", addr)
	}
	if port == "" || port == "0" {
		return "", fmt.Errorf("peer address %q has no dialable port", addr)
	}
	return net.JoinHostPort(host, port), nil
}
