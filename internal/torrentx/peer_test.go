// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// openPeer starts a hybrid peer on a private directory.
func openPeer(t *testing.T, root, name string) *torrentx.Peer {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create peer directory: %v", err)
	}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: dir})
	if err != nil {
		t.Fatalf("OpenPeer: %v", err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

// TestPeerServesWhatItFetched is the G10 item 4 acceptance test: a client that
// downloaded a torrent is a seeder for the next one, without any extra setup. It
// is asserted on counters, because success alone cannot tell a download from a
// rumour.
func TestPeerServesWhatItFetched(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// Several pieces so the transfer is a real piece exchange, not one blob.
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength*2+1013)

	publisher := openPeer(t, root, "publisher")
	if _, err := publisher.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      seeder.Addrs(),
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	}); err != nil {
		t.Fatalf("publisher fetch: %v", err)
	}

	consumer := openPeer(t, root, "consumer")
	if _, err := consumer.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      publisher.Addrs(),
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	}); err != nil {
		t.Fatalf("consumer fetch from a peer that only downloaded: %v", err)
	}
	if uploaded := publisher.Uploaded(desc.InfoHash); uploaded < desc.Size/2 {
		t.Fatalf("publisher uploaded %d of %d bytes: a fetched torrent was not served", uploaded, desc.Size)
	}
	if downloaded := consumer.Downloaded(desc.InfoHash); downloaded < desc.Size/2 {
		t.Fatalf("consumer downloaded %d of %d bytes", downloaded, desc.Size)
	}
	if hashes := publisher.Hashes(); len(hashes) != 1 || hashes[0] != desc.InfoHash {
		t.Fatalf("publisher holds %v, want just %s", hashes, desc.InfoHash)
	}
}

// TestPeerWaitsForPeersInsteadOfFailing is G10 item 2: "no peers yet" is a wait
// when discovery is configured, and the wait is bounded with a remedy.
func TestPeerWaitsForPeersInsteadOfFailing(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength+512)

	peer := openPeer(t, root, "waiter")
	var rounds atomic.Int32
	discover := func(context.Context) ([]string, error) {
		// The first two lookups find nobody, exactly like a fresh announce.
		if rounds.Add(1) <= 2 {
			return nil, nil
		}
		return seeder.Addrs(), nil
	}
	if _, err := peer.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Discover:   discover,
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	}); err != nil {
		t.Fatalf("fetch with delayed discovery: %v", err)
	}
	if rounds.Load() < 3 {
		t.Fatalf("discovery was polled %d times, want it retried", rounds.Load())
	}
}

// TestFetchWithoutPeersNamesTheRemedy proves the bounded failure of §9.7: no
// discovery, no peers, an immediate error that says what to do about it.
func TestFetchWithoutPeersNamesTheRemedy(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	desc, _ := stageAndSeed(t, ctx, root, 4096)
	peer := openPeer(t, root, "lonely")
	_, err := peer.Fetch(ctx, torrentx.FetchSpec{Metainfo: desc.Metainfo, Timeout: 5 * time.Second})
	if !errors.Is(err, torrentx.ErrNoPeers) {
		t.Fatalf("fetch without peers = %v, want ErrNoPeers", err)
	}
	if !strings.Contains(err.Error(), "GOT_DHT") && !strings.Contains(err.Error(), "peer") {
		t.Fatalf("error does not name the remedy: %v", err)
	}
}

// TestFetchSurvivesAVanishedPeer proves §9.7's churn rule: a peer that is gone
// costs nothing when another one holds the pieces.
func TestFetchSurvivesAVanishedPeer(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength+777)

	// A dead peer: an address that has just stopped listening.
	dead, err := torrentx.Seed(ctx, filepath.Join(root, "stage"), "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("second seeder: %v", err)
	}
	deadAddrs := dead.Addrs()
	dead.Close()

	peer := openPeer(t, root, "survivor")
	peers := append([]string{}, deadAddrs...)
	peers = append(peers, seeder.Addrs()...)
	if _, err := peer.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      peers,
		WantSHA256: desc.SHA256,
		Timeout:    60 * time.Second,
	}); err != nil {
		t.Fatalf("fetch with one dead peer and one live peer: %v", err)
	}
}

// TestPeerServesWhileItDownloads pins the hybrid half of G10 item 4: a peer that
// is still filling its own copy uploads the pieces it already verified, so a
// clone does not have to wait for the downloader to finish before it contributes.
func TestPeerServesWhileItDownloads(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	// Many pieces, so "still downloading" is a real interval and not one blob.
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength*24+17)

	hybrid := openPeer(t, root, "hybrid")
	started := make(chan struct{})
	go func() {
		close(started)
		_, _ = hybrid.Fetch(ctx, torrentx.FetchSpec{
			Metainfo:   desc.Metainfo,
			Peers:      seeder.Addrs(),
			WantSHA256: desc.SHA256,
			Timeout:    90 * time.Second,
		})
	}()
	<-started

	// Sample the hybrid while the second consumer runs: the claim is that it
	// uploads *while* its own copy is incomplete, which is stricter than uploading
	// after it finished.
	var sawPartialUpload atomic.Bool
	stopSampling := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			select {
			case <-stopSampling:
				return
			default:
			}
			partial := hybrid.Downloaded(desc.InfoHash) < desc.Size
			if partial && hybrid.Uploaded(desc.InfoHash) > 0 {
				sawPartialUpload.Store(true)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()

	// A second consumer starts against the hybrid immediately: it can only make
	// progress on pieces the hybrid already verified.
	early := openPeer(t, root, "early")
	path, err := early.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      hybrid.Addrs(),
		WantSHA256: desc.SHA256,
		Timeout:    90 * time.Second,
	})
	if err != nil {
		t.Fatalf("clone from a peer that is still downloading: %v", err)
	}
	if path == "" {
		t.Fatal("no path returned")
	}
	if uploaded := hybrid.Uploaded(desc.InfoHash); uploaded == 0 {
		t.Fatalf("hybrid peer uploaded nothing for %s", desc.InfoHash)
	}
	if downloaded := hybrid.Downloaded(desc.InfoHash); downloaded == 0 {
		t.Fatalf("hybrid peer downloaded nothing for %s", desc.InfoHash)
	}
	if early.Downloaded(desc.InfoHash) == 0 {
		t.Fatalf("early consumer received nothing from the hybrid peer")
	}
	close(stopSampling)
	<-sampled
	if !sawPartialUpload.Load() {
		t.Fatalf("the hybrid peer only uploaded after it had everything: no serve-while-downloading observed")
	}
}

// TestFetchSurvivesAPeerDyingMidTransfer is the churn half of G10 item 3: a
// seeder that vanishes while pieces are in flight must not fail the transfer when
// another peer still holds them. The kill is timed off the byte counter, so it
// happens during the transfer rather than before it.
func TestFetchSurvivesAPeerDyingMidTransfer(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	// Big enough that a mid-transfer kill is a real window, not a coin flip.
	desc, survivor := stageAndSeed(t, ctx, root, artifact.PieceLength*48+4093)

	going, err := torrentx.Seed(ctx, filepath.Join(root, "stage"), "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("second seeder: %v", err)
	}
	peers := append([]string{}, going.Addrs()...)
	peers = append(peers, survivor.Addrs()...)

	peer := openPeer(t, root, "churn")
	type outcome struct {
		path string
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		path, err := peer.Fetch(ctx, torrentx.FetchSpec{
			Metainfo:   desc.Metainfo,
			Peers:      peers,
			WantSHA256: desc.SHA256,
			Timeout:    150 * time.Second,
		})
		done <- outcome{path: path, err: err}
	}()

	// Wait until bytes are actually moving from the peers, then take one away.
	deadline := time.Now().Add(60 * time.Second)
	for peer.Downloaded(desc.InfoHash) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the transfer never started, so a mid-transfer kill proves nothing")
		}
		time.Sleep(time.Millisecond)
	}
	going.Close()

	result := <-done
	if result.err != nil {
		t.Fatalf("fetch after a seeder died mid-transfer: %v", result.err)
	}
	if result.path == "" {
		t.Fatal("no path returned")
	}
	if uploaded := survivor.Uploaded(desc.InfoHash); uploaded == 0 {
		t.Fatal("the surviving seeder uploaded nothing, so it did not carry the transfer")
	}
}
