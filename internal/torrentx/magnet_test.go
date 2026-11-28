// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// stageTwo files two artifacts into one staging directory so a single seeding
// client can serve both, which is what a publication does with its bundle and
// its snapshot document.
func stageTwo(t *testing.T, root string, size int) (artifact.Descriptor, artifact.Descriptor, string) {
	t.Helper()
	staging, err := artifact.NewDir(filepath.Join(root, "stage"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	descs := make([]artifact.Descriptor, 0, 2)
	for i, name := range []string{"got-1.bundle", "got1abc.1.snapshot.json"} {
		src := filepath.Join(root, name)
		data := make([]byte, size+i*137)
		for j := range data {
			data[j] = byte((j*31 + i) % 251)
		}
		if err := os.WriteFile(src, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		desc, err := staging.Ingest(src, name)
		if err != nil {
			t.Fatalf("Ingest %s: %v", name, err)
		}
		descs = append(descs, desc)
	}
	return descs[0], descs[1], staging.Path()
}

// TestSeedSeveralTorrentsAndFetchByInfoHash is the M10 transport test: one
// client seeds two torrents, a second client learns each info dict over BEP-9
// from the peer hint, and downloads a file whose metainfo it never had.
func TestSeedSeveralTorrentsAndFetchByInfoHash(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	bundle, snap, dataDir := stageTwo(t, root, artifact.PieceLength+4096)
	seeder, err := torrentx.Seed(ctx, dataDir, "127.0.0.1:0", bundle.Metainfo, snap.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)
	if got := seeder.SeededInfoHashes(); len(got) != 2 || got[0] != bundle.InfoHash || got[1] != snap.InfoHash {
		t.Fatalf("SeededInfoHashes = %v, want [%s %s]", got, bundle.InfoHash, snap.InfoHash)
	}
	checkMetadata(t, ctx, root, snap, seeder.Addrs())
	checkDownloadByInfoHash(t, ctx, root, dataDir, snap, seeder.Addrs())
}

// checkMetadata proves BEP-9 supplies the info dict of a torrent the client
// only knows by info-hash.
func checkMetadata(t *testing.T, ctx context.Context, root string, snap artifact.Descriptor, peers []string) {
	t.Helper()
	info, miBytes, err := torrentx.Metadata(ctx, torrentx.MetadataSpec{
		DataDir:  filepath.Join(root, "meta"),
		InfoHash: snap.InfoHash,
		Peers:    peers,
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	if info.Name != snap.Name || info.Length != snap.Size || info.InfoHash != snap.InfoHash {
		t.Fatalf("metadata = %+v, want name %s length %d infohash %s", info, snap.Name, snap.Size, snap.InfoHash)
	}
	if len(miBytes) == 0 {
		t.Fatal("Metadata returned no metainfo bytes")
	}
}

// checkDownloadByInfoHash proves the whole file can be fetched from nothing but
// its info-hash and peer hints, and that the bytes match the staged ones.
func checkDownloadByInfoHash(t *testing.T, ctx context.Context, root, dataDir string,
	snap artifact.Descriptor, peers []string,
) {
	t.Helper()
	downloadDir := filepath.Join(root, "download")
	got, _, path, err := torrentx.DownloadByInfoHash(ctx, torrentx.ByInfoHashSpec{
		DataDir:  downloadDir,
		InfoHash: snap.InfoHash,
		Peers:    peers,
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("DownloadByInfoHash: %v", err)
	}
	if got.InfoHash != snap.InfoHash {
		t.Fatalf("downloaded info-hash = %s, want %s", got.InfoHash, snap.InfoHash)
	}
	if path != filepath.Join(downloadDir, snap.Name) {
		t.Fatalf("path = %q, want %q", path, filepath.Join(downloadDir, snap.Name))
	}
	want, err := os.ReadFile(filepath.Join(dataDir, snap.Name))
	if err != nil {
		t.Fatalf("read staged snapshot: %v", err)
	}
	downloaded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if string(downloaded) != string(want) {
		t.Fatal("downloaded snapshot bytes differ from the staged ones")
	}
}

// TestMetadataRejectsBadInput covers the boundaries a magnet can hit before any
// bytes move.
func TestMetadataRejectsBadInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cases := []struct {
		name string
		spec torrentx.MetadataSpec
		want string
	}{
		{name: "short hash", spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: "0123",
			Peers: []string{"127.0.0.1:1"}}, want: "want 40"},
		{name: "uppercase hash",
			spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: strings.Repeat("A", 40),
				Peers: []string{"127.0.0.1:1"}}, want: "not lowercase"},
		{name: "not hex",
			spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: strings.Repeat("z", 40),
				Peers: []string{"127.0.0.1:1"}}, want: "not hexadecimal"},
		{name: "zero hash",
			spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: strings.Repeat("0", 40),
				Peers: []string{"127.0.0.1:1"}}, want: "zero hash"},
		{name: "no peers",
			spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: strings.Repeat("a", 40)},
			want: "no peers supplied"},
		{name: "wildcard peer",
			spec: torrentx.MetadataSpec{DataDir: t.TempDir(), InfoHash: strings.Repeat("a", 40),
				Peers: []string{"0.0.0.0:6881"}}, want: "not dialable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := torrentx.Metadata(ctx, tc.spec); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Metadata error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestDiscoverSuppliesThePeers proves a transfer with no peer hints at all
// completes when discovery answers: this is the peer-less magnet path, where
// every peer address comes from the Discover callback instead of the link.
func TestDiscoverSuppliesThePeers(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	bundle, snap, dataDir := stageTwo(t, root, artifact.PieceLength+4096)
	seeder, err := torrentx.Seed(ctx, dataDir, "127.0.0.1:0", bundle.Metainfo, snap.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)

	hints := seeder.Addrs()
	discover := func(ctx context.Context) ([]string, error) { return hints, nil }
	// Metadata by discovery alone, then the whole file by discovery alone: the
	// two halves of a peer-less magnet resolution, neither given a single hint.
	info, miBytes, err := torrentx.Metadata(ctx, torrentx.MetadataSpec{
		DataDir:  filepath.Join(root, "meta"),
		InfoHash: snap.InfoHash,
		Discover: discover,
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("Metadata with discovery only: %v", err)
	}
	if info.InfoHash != snap.InfoHash || len(miBytes) == 0 {
		t.Fatalf("metadata = %+v, want %s and non-empty metainfo", info, snap.InfoHash)
	}
	got, _, path, err := torrentx.DownloadByInfoHash(ctx, torrentx.ByInfoHashSpec{
		DataDir:  filepath.Join(root, "download"),
		InfoHash: snap.InfoHash,
		Discover: discover,
		Timeout:  60 * time.Second,
	})
	if err != nil {
		t.Fatalf("DownloadByInfoHash with discovery only: %v", err)
	}
	if got.InfoHash != snap.InfoHash {
		t.Fatalf("downloaded info-hash = %s, want %s", got.InfoHash, snap.InfoHash)
	}
	staged, err := os.ReadFile(filepath.Join(dataDir, snap.Name))
	if err != nil {
		t.Fatalf("read staged snapshot: %v", err)
	}
	downloaded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if string(downloaded) != string(staged) {
		t.Fatal("discovery-only download differs from the staged bytes")
	}
}

// TestMetadataTimesOut proves the resolver gives up instead of hanging when the
// peers it was given do not serve the requested torrent.
func TestMetadataTimesOut(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	bundle, _, dataDir := stageTwo(t, root, 8192)
	seeder, err := torrentx.Seed(ctx, dataDir, "127.0.0.1:0", bundle.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)
	// A hash the seeder does not have: loopback peer, wrong torrent.
	_, _, err = torrentx.Metadata(ctx, torrentx.MetadataSpec{
		DataDir:  filepath.Join(root, "meta"),
		InfoHash: strings.Repeat("b", 40),
		Peers:    seeder.Addrs(),
		Timeout:  500 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("Metadata succeeded for a torrent the peer does not serve")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Metadata error = %v, want a timeout", err)
	}
}
