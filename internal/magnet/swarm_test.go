// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// fakeSwarm is the discovery stand-in for the swarm seam: it hands out a fixed
// peer list and records every announcement, so a test can prove both halves of
// the contract without a DHT.
type fakeSwarm struct {
	peers     []string
	mu        sync.Mutex
	announced map[string]int
}

func (f *fakeSwarm) PeersFor(_ context.Context, _ string) ([]string, error) {
	return f.peers, nil
}

func (f *fakeSwarm) Announce(infoHash string, port int) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.announced == nil {
		f.announced = make(map[string]int)
	}
	f.announced[infoHash] = port
	return func() {}, nil
}

func (f *fakeSwarm) announcements() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]int, len(f.announced))
	for hash, port := range f.announced {
		out[hash] = port
	}
	return out
}

// peerlessFixture stages a real signed snapshot, and returns a source built
// from a magnet that carries no peer hints at all — the shape of a link shared
// without addresses — plus the staging directory the document sits in, ready to
// be seeded.
func peerlessFixture(t *testing.T) (*magnet.Source, artifact.Descriptor, []byte, string) {
	t.Helper()
	repo, document := signedFixtureSnapshot(t)
	name := magnet.SnapshotName(repo, 3)
	root := t.TempDir()
	desc := ingestFixtureSnapshot(t, root, name, document)
	source, err := magnet.NewSource(
		magnet.Link{SnapshotInfoHash: desc.InfoHash, Name: name, Length: desc.Size}.String(),
		root, time.Minute)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	return source, desc, document, filepath.Join(root, "staging")
}

// TestPeerlessSourceResolvesThroughSwarm is the heart of the peer-less magnet
// fix: a link with no x.pe at all resolves when a Swarm is attached, every peer
// address coming from discovery — and the resolution ends with the source
// announcing the snapshot it now holds, because every holder announces (§9.6).
func TestPeerlessSourceResolvesThroughSwarm(t *testing.T) {
	source, desc, document, staging := peerlessFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	seeder, err := torrentx.Seed(ctx, staging, "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)

	fake := &fakeSwarm{peers: seeder.Addrs()}
	source.AttachSwarm(fake, func(string) {})
	// The swarm-held peer keeps the magnet cache's piece database open, and
	// Windows refuses to delete an open file, so release it before the TempDir
	// cleanup runs.
	t.Cleanup(func() { _ = source.Close() })
	got, err := source.Resolve(ctx)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Cached {
		t.Fatal("a discovery-backed resolution was answered from an empty cache")
	}
	if string(got.Bytes) != string(document) {
		t.Fatal("the transfer delivered bytes other than the signed document")
	}
	announced := fake.announcements()
	if announced[desc.InfoHash] <= 0 {
		t.Fatalf("announcements = %v, want %s advertised at a dialable port", announced, desc.InfoHash)
	}
}

// TestPeerlessSourceMetainfoThroughSwarm proves the chunk-metadata half of a
// peer-less clone: MetainfoFor resolves an artifact's info dict over BEP-9 with
// discovery alone.
func TestPeerlessSourceMetainfoThroughSwarm(t *testing.T) {
	source, desc, _, staging := peerlessFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	seeder, err := torrentx.Seed(ctx, staging, "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)

	fake := &fakeSwarm{peers: seeder.Addrs()}
	source.AttachSwarm(fake, func(string) {})
	// The swarm-held peer keeps the magnet cache's piece database open, and
	// Windows refuses to delete an open file, so release it before the TempDir
	// cleanup runs.
	t.Cleanup(func() { _ = source.Close() })
	miBytes, err := source.MetainfoFor(ctx, desc.InfoHash)
	if err != nil {
		t.Fatalf("MetainfoFor: %v", err)
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		t.Fatalf("Parse exchanged metainfo: %v", err)
	}
	if info.InfoHash != desc.InfoHash || info.Name != desc.Name || info.Length != desc.Size {
		t.Fatalf("exchanged metainfo = %+v, want %s/%s/%d", info, desc.InfoHash, desc.Name, desc.Size)
	}
}

// TestPeerlessSourceWithoutSwarmIsAvailabilityError pins the behavior of a
// peer-less source nobody attached discovery to: the transfer fails as the
// availability problem it is — never silently, never as an integrity failure.
// The locator wiring refuses this combination earlier; the source keeps the
// honest answer for direct callers.
func TestPeerlessSourceWithoutSwarmIsAvailabilityError(t *testing.T) {
	source, _, _, _ := peerlessFixture(t)
	if _, err := source.Resolve(testCtx(t)); !errors.Is(err, magnet.ErrOffline) {
		t.Fatalf("Resolve without discovery = %v, want ErrOffline", err)
	}
}

// TestCloseIsIdempotent proves closing twice and closing a hint-only source are
// both no-ops, so every caller can defer Close unconditionally.
func TestCloseIsIdempotent(t *testing.T) {
	source, desc, _, _ := peerlessFixture(t)
	source.AttachSwarm(&fakeSwarm{}, func(string) {})
	if err := source.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := source.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	hinted, err := magnet.NewSource(
		magnet.Link{SnapshotInfoHash: desc.InfoHash, Name: desc.Name, Length: desc.Size,
			Peers: []string{"127.0.0.1:1"}}.String(),
		t.TempDir(), time.Minute)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	if err := hinted.Close(); err != nil {
		t.Fatalf("hint-only Close: %v", err)
	}
}
