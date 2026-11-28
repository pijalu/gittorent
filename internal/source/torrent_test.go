// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/source"
)

// peerless is a syntactically complete magnet link with no peer hints.
func peerless(t *testing.T) string {
	t.Helper()
	return "magnet:?xt=urn:btih:" + strings.Repeat("7", 40)
}

// hinted is the same link with one peer hint.
func hinted(t *testing.T) string {
	t.Helper()
	return peerless(t) + "&x.pe=127.0.0.1:51413"
}

// withoutDiscovery runs f with GOT_DHT switched off, the way --offline and the
// test harness set it.
func withoutDiscovery(t *testing.T) {
	t.Helper()
	t.Setenv(dhtx.EnvDHT, "off")
}

// withLoopbackDiscovery runs f with discovery on but bound to loopback and
// pointed at a bootstrap node that does not exist: the node starts, so the
// wiring under test is real, while no public router is ever contacted.
func withLoopbackDiscovery(t *testing.T) {
	t.Helper()
	t.Setenv(dhtx.EnvDHT, "on")
	t.Setenv(dhtx.EnvListen, "127.0.0.1:0")
	t.Setenv(dhtx.EnvBootstrap, "127.0.0.1:1")
}

// TestHintedLocatorNeedsNoDiscovery pins the unchanged behavior of a link that
// carries its own peers: it resolves to a source with no discovery attached,
// even when the DHT is off. The hints are the network definition the publisher
// chose.
func TestHintedLocatorNeedsNoDiscovery(t *testing.T) {
	withoutDiscovery(t)
	src, err := source.MagnetFor(hinted(t), t.TempDir(), time.Minute, nil)
	if err != nil {
		t.Fatalf("MagnetFor: %v", err)
	}
	defer releaseSource(t, src)
	if _, ok := src.(interface {
		Announce(string, int) (func(), error)
	}); ok {
		t.Fatal("a hinted magnet resolved to a source with an announce capability")
	}
}

// TestPeerlessLocatorWithDiscoveryOffIsRefused is the loud half of #32: a
// peer-less link with the DHT off is refused as the configuration error it is,
// naming the remedy, instead of stalling on peers that cannot arrive.
func TestPeerlessLocatorWithDiscoveryOffIsRefused(t *testing.T) {
	withoutDiscovery(t)
	_, err := source.MagnetFor(peerless(t), t.TempDir(), time.Minute, nil)
	if !errors.Is(err, dhtx.ErrDiscoveryOff) {
		t.Fatalf("MagnetFor(peer-less, DHT off) = %v, want ErrDiscoveryOff", err)
	}
	for _, remedy := range []string{"GOT_DHT", "--peer"} {
		if !strings.Contains(err.Error(), remedy) {
			t.Fatalf("refusal %q does not mention %q", err, remedy)
		}
	}
}

// TestPeerlessPackedAndTorrentFileAreRefusedToo proves the refusal covers every
// locator form that runs the magnet path: a packed link and a torrent file can
// be peer-less just as a magnet can.
func TestPeerlessPackedAndTorrentFileAreRefusedToo(t *testing.T) {
	withoutDiscovery(t)
	if _, err := source.PackedFor(peerlessPacked(t), t.TempDir(), time.Minute, nil); !errors.Is(err, dhtx.ErrDiscoveryOff) {
		t.Fatalf("PackedFor(peer-less, DHT off) = %v, want ErrDiscoveryOff", err)
	}
	path := peerlessTorrentFile(t)
	if _, err := source.TorrentFileFor(path, t.TempDir(), time.Minute, nil); !errors.Is(err, dhtx.ErrDiscoveryOff) {
		t.Fatalf("TorrentFileFor(peer-less, DHT off) = %v, want ErrDiscoveryOff", err)
	}
}

// TestPeerlessLocatorAttachesDiscovery proves the other half: with discovery on,
// the same link resolves to a source that can both find peers for an info-hash
// and announce what it holds, and keeps the locator's own rendering.
func TestPeerlessLocatorAttachesDiscovery(t *testing.T) {
	withLoopbackDiscovery(t)
	link := peerless(t)
	src, err := source.MagnetFor(link, t.TempDir(), time.Minute, nil)
	if err != nil {
		t.Fatalf("MagnetFor: %v", err)
	}
	defer releaseSource(t, src)
	if _, ok := src.(interface {
		Announce(string, int) (func(), error)
	}); !ok {
		t.Fatal("a peer-less magnet resolved without an announce capability")
	}
	if s, ok := src.(interface{ String() string }); !ok || s.String() != link {
		t.Fatalf("String() = %v, want the link unchanged", src)
	}
}

// TestForRoutesPeerlessMagnetThroughTheSameRule proves source.For — the helper
// and pull path — applies the identical rule, so a locator means the same thing
// in every process.
func TestForRoutesPeerlessMagnetThroughTheSameRule(t *testing.T) {
	withoutDiscovery(t)
	if _, err := source.For("got::"+peerless(t), t.TempDir(), time.Minute, nil); !errors.Is(err, dhtx.ErrDiscoveryOff) {
		t.Fatalf("For(got::peer-less, DHT off) = %v, want ErrDiscoveryOff", err)
	}
	withLoopbackDiscovery(t)
	src, err := source.For("got::"+peerless(t), t.TempDir(), time.Minute, nil)
	if err != nil {
		t.Fatalf("For(got::peer-less, DHT on): %v", err)
	}
	defer releaseSource(t, src)
}

// TestHintedRoutingThroughForIsUnchanged proves the got:: routing keeps a
// hinted magnet exactly as it was, DHT on or off.
func TestHintedRoutingThroughForIsUnchanged(t *testing.T) {
	withoutDiscovery(t)
	src, err := source.For("got::"+hinted(t), t.TempDir(), time.Minute, nil)
	if err != nil {
		t.Fatalf("For(got::hinted, DHT off): %v", err)
	}
	defer releaseSource(t, src)
}

// releaseSource releases whatever a constructed source holds: a source built
// with discovery attached owns a UDP socket until this runs. The follow tests
// declare the same tiny helper under their own name, so the suites stay
// independent.
func releaseSource(t *testing.T, src any) {
	t.Helper()
	c, ok := src.(interface{ Close() error })
	if !ok {
		return
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// peerlessPacked builds a packed link with no peers from a syntactically valid
// key and info-hash. The packed wire format carries a peer count, so zero is a
// well-formed value a third party can emit.
func peerlessPacked(t *testing.T) string {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("identity.Generate: %v", err)
	}
	link := packed.Link{
		Public:           key.Public(),
		Sequence:         1,
		SnapshotInfoHash: strings.Repeat("8", 40),
	}
	uri, err := link.String()
	if err != nil {
		t.Fatalf("packed link: %v", err)
	}
	return uri
}

// peerlessTorrentFile writes a torrent document with no `nodes` list, the way a
// third-party torrent file can arrive: a real snapshot-shaped info dict, the
// publisher's addresses simply absent.
func peerlessTorrentFile(t *testing.T) string {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("identity.Generate: %v", err)
	}
	root := t.TempDir()
	document := strings.Repeat("peerless torrent body\n", 16)
	src := filepath.Join(root, "document")
	if err := os.WriteFile(src, []byte(document), 0o600); err != nil {
		t.Fatalf("write document: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(root, "staging"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(src, magnet.SnapshotName(key.ID(), 1))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	path := filepath.Join(root, "peerless.torrent")
	if err := os.WriteFile(path, desc.Metainfo, 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	return path
}
