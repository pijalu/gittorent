// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// stageAndSeed writes a bundle of the given size, stages it, and seeds it. The
// seeder is closed when the test ends.
func stageAndSeed(t *testing.T, ctx context.Context, root string, size int) (artifact.Descriptor, *torrentx.Seeder) {
	t.Helper()
	srcPath := filepath.Join(root, "repo.bundle")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i * 31) % 251)
	}
	if err := os.WriteFile(srcPath, data, 0o600); err != nil {
		t.Fatalf("write source bundle: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(root, "stage"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(srcPath, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	seeder, err := torrentx.Seed(ctx, staging.Path(), "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)
	return desc, seeder
}

// TestLoopbackSeedDownload is the M3 acceptance test: a real artifact is
// staged, seeded by one client, and downloaded by a second client over a real
// loopback BitTorrent connection. The downloaded bytes must hash identically.
func TestLoopbackSeedDownload(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Several pieces, plus a ragged tail, so the piece layer is exercised.
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength*3+7919)
	if got := seeder.InfoHash(); got != desc.InfoHash {
		t.Fatalf("seeder info-hash = %s, want %s", got, desc.InfoHash)
	}
	downloadDir := filepath.Join(root, "download")
	if err := os.MkdirAll(downloadDir, 0o700); err != nil {
		t.Fatalf("create download dir: %v", err)
	}
	peers := seeder.Addrs()
	if len(peers) == 0 {
		t.Fatal("seeder reported no peers")
	}
	path, err := torrentx.Download(ctx, torrentx.DownloadSpec{
		DataDir:    downloadDir,
		Metainfo:   desc.Metainfo,
		Peers:      peers,
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if path != filepath.Join(downloadDir, desc.Name) {
		t.Fatalf("downloaded path = %q, want %q", path, filepath.Join(downloadDir, desc.Name))
	}
	got, gotSize, err := fsx.HashFile(path)
	if err != nil {
		t.Fatalf("hash download: %v", err)
	}
	if got != desc.SHA256 || gotSize != desc.Size {
		t.Fatalf("downloaded %s/%d, want %s/%d", got, gotSize, desc.SHA256, desc.Size)
	}
	want, err := os.ReadFile(filepath.Join(root, "repo.bundle"))
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	downloaded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if string(downloaded) != string(want) {
		t.Fatal("downloaded bytes differ from the staged bundle")
	}
}

func TestDownloadRejectsWrongDigest(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength+17)
	downloadDir := filepath.Join(root, "download")
	if err := os.MkdirAll(downloadDir, 0o700); err != nil {
		t.Fatalf("create download dir: %v", err)
	}
	want := make([]byte, 32)
	for i := range want {
		want[i] = 0xab
	}
	_, err := torrentx.Download(ctx, torrentx.DownloadSpec{
		DataDir:    downloadDir,
		Metainfo:   desc.Metainfo,
		Peers:      seeder.Addrs(),
		WantSHA256: formatHex(want),
		Timeout:    60 * time.Second,
	})
	if !errors.Is(err, torrentx.ErrArtifactMismatch) {
		t.Fatalf("Download error = %v, want ErrArtifactMismatch", err)
	}
}

func TestDownloadRejectsHostileMetainfo(t *testing.T) {
	dir := t.TempDir()
	_, err := torrentx.Download(context.Background(), torrentx.DownloadSpec{
		DataDir:  dir,
		Metainfo: []byte("garbage"),
		Peers:    []string{"127.0.0.1:1"},
	})
	if !errors.Is(err, artifact.ErrUnsafeMetainfo) {
		t.Fatalf("Download error = %v, want ErrUnsafeMetainfo", err)
	}
}

func TestDownloadRequiresPeers(t *testing.T) {
	root := t.TempDir()
	srcPath := filepath.Join(root, "repo.bundle")
	if err := os.WriteFile(srcPath, make([]byte, 4096), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(root, "stage"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(srcPath, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if _, err := torrentx.Download(context.Background(), torrentx.DownloadSpec{
		DataDir:  filepath.Join(root, "download"),
		Metainfo: desc.Metainfo,
	}); err == nil {
		t.Fatal("Download accepted an empty peer list")
	}
}

// TestPeerAddrAcceptsEveryDialableHost pins the rule that makes a distributed swarm
// possible: a hint may name any host another machine can dial — a LAN address, a
// public address or a DNS name. Only addresses that name no single reachable peer
// are refused, because dialling those can only time out.
func TestPeerAddrAcceptsEveryDialableHost(t *testing.T) {
	accepted := []string{
		"127.0.0.1:6881",
		"192.168.0.137:6881",
		"203.0.113.7:51413",
		"seed.example.com:6881",
		"evil.example.com:1", // a hint is a hint; the bytes it leads to are still verified
		"[::1]:6881",
		"[2001:db8::1]:6881",
	}
	for _, addr := range accepted {
		if got, err := torrentx.PeerAddr(addr); err != nil {
			t.Fatalf("PeerAddr(%q) = %v, want it accepted", addr, err)
		} else if got == "" {
			t.Fatalf("PeerAddr(%q) returned an empty address", addr)
		}
	}
	rejected := []string{
		"0.0.0.0:6881", // the wildcard binds every address local to this host
		"[::]:6881",
		":6881",        // no host at all
		"127.0.0.1",    // no port: SplitHostPort rejects it
		"127.0.0.1:0",  // port 0 names no listener
		"127.0.0.1:",   // empty port
		"239.0.0.1:1",  // multicast is not a peer
		"127.0.0.1:-1", // out of range
		"127.0.0.1:65536",
		"127.0.0.1:http",
	}
	for _, addr := range rejected {
		if got, err := torrentx.PeerAddr(addr); err == nil {
			t.Fatalf("PeerAddr(%q) = %q, want it rejected", addr, got)
		}
	}
}

func formatHex(b []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, hexdigits[c>>4], hexdigits[c&0x0f])
	}
	return string(out)
}
