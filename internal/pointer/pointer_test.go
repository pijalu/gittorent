// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package pointer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/pointer"
)

func validPointer() pointer.Pointer {
	return pointer.Pointer{
		Format:         pointer.Format,
		Repository:     "got1abc",
		Sequence:       1,
		Snapshot:       "snapshots/1.json",
		SnapshotSHA256: strings.Repeat("a", 64),
		Artifacts:      []pointer.ArtifactLink{{InfoHash: strings.Repeat("b", 40), Torrent: "staging/1/a.torrent"}},
		Peers:          []string{"127.0.0.1:6881"},
	}
}

func TestParseRoundTrip(t *testing.T) {
	data, err := json.Marshal(validPointer())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	p, err := pointer.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.Sequence != 1 || len(p.Artifacts) != 1 || p.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("Parse = %+v", p)
	}
}

func TestParseRejectsHostileDocuments(t *testing.T) {
	mutations := map[string]func(*pointer.Pointer){
		"zero sequence":  func(p *pointer.Pointer) { p.Sequence = 0 },
		"wrong format":   func(p *pointer.Pointer) { p.Format = 99 },
		"empty snapshot": func(p *pointer.Pointer) { p.Snapshot = "" },
		"no artifacts":   func(p *pointer.Pointer) { p.Artifacts = nil },
		"empty infohash": func(p *pointer.Pointer) { p.Artifacts[0].InfoHash = "" },
		"empty torrent":  func(p *pointer.Pointer) { p.Artifacts[0].Torrent = "" },
		"too many peers": func(p *pointer.Pointer) { p.Peers = make([]string, pointer.MaxPeers+1) },
		"short digest":   func(p *pointer.Pointer) { p.SnapshotSHA256 = strings.Repeat("a", 63) },
		"non-hex digest": func(p *pointer.Pointer) { p.SnapshotSHA256 = strings.Repeat("g", 64) },
		"upper digest":   func(p *pointer.Pointer) { p.SnapshotSHA256 = strings.ToUpper(strings.Repeat("a", 64)) },
	}
	for name, mutate := range mutations {
		p := validPointer()
		mutate(&p)
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if _, err := pointer.Parse(data); !errors.Is(err, pointer.ErrBadPointer) {
			t.Fatalf("Parse(%s) error = %v, want ErrBadPointer", name, err)
		}
	}

	raw := map[string]any{}
	data, _ := json.Marshal(validPointer())
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw["trustMe"] = true
	withUnknown, _ := json.Marshal(raw)
	if _, err := pointer.Parse(withUnknown); err == nil {
		t.Fatal("Parse accepted an unknown top-level field")
	}
	if _, err := pointer.Parse(nil); err == nil {
		t.Fatal("Parse accepted an empty document")
	}
	if _, err := pointer.Parse(make([]byte, pointer.MaxPointerBytes+1)); err == nil {
		t.Fatal("Parse accepted an oversized document")
	}
	if _, err := pointer.Parse([]byte(`{"format":1,"sequence":1,"snapshot":"a"}{"extra":1}`)); err == nil {
		t.Fatal("Parse accepted trailing data")
	}
}

// writeFixture writes a pointer plus referenced files under dir.
func writeFixture(t *testing.T, pointerDoc pointer.Pointer) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"snapshots/1.json", "staging/1/a.torrent"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	data, err := json.Marshal(pointerDoc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := filepath.Join(dir, "pointer.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	return path
}

func TestFileResolverReadsSnapshotAndPeers(t *testing.T) {
	path := writeFixture(t, validPointer())
	resolved, err := pointer.FileResolver{Path: path}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if string(resolved.Bytes) != "payload" {
		t.Fatalf("Resolve bytes = %q", resolved.Bytes)
	}
	if resolved.SnapshotSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("Resolve digest = %q, want the pointer's promise", resolved.SnapshotSHA256)
	}
	if len(resolved.Peers) != 1 {
		t.Fatalf("Resolve peers = %v", resolved.Peers)
	}
	mi, err := pointer.FileResolver{Path: path}.MetainfoFor(context.Background(), strings.Repeat("b", 40))
	if err != nil {
		t.Fatalf("MetainfoFor: %v", err)
	}
	if string(mi) != "payload" {
		t.Fatalf("MetainfoFor bytes = %q", mi)
	}
	if _, err := pointer.ReadArtifactMetainfo(path, strings.Repeat("c", 40)); err == nil {
		t.Fatal("ReadArtifactMetainfo returned bytes for an unlisted info-hash")
	}
}

func TestFileResolverRejectsEscapingRelativeLocation(t *testing.T) {
	doc := validPointer()
	doc.Snapshot = "../outside.json"
	path := writeFixture(t, doc)
	if _, err := (pointer.FileResolver{Path: path}).Resolve(context.Background()); err == nil {
		t.Fatal("Resolve accepted a pointer location escaping its directory")
	} else if !errors.Is(err, pointer.ErrBadPointer) {
		t.Fatalf("Resolve error = %v, want ErrBadPointer", err)
	}
}

func TestFileResolverAcceptsAbsoluteLocation(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(target, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	doc := validPointer()
	doc.Snapshot = target
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := filepath.Join(dir, "pointer.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	resolved, err := pointer.FileResolver{Path: path}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if string(resolved.Bytes) != "payload" {
		t.Fatalf("Resolve bytes = %q", resolved.Bytes)
	}
}

// TestPointerTrackerTiers covers the locator's announce carrier: tiers round
// trip, the resolver hands them to the fetch stage, and the counters and
// shapes that would silently drop an announce slot are refused.
func TestPointerTrackerTiers(t *testing.T) {
	primary := "http://tracker.example:6969/announce"
	backup := "udp://backup.example:6969/announce"

	doc := validPointer()
	doc.Trackers = [][]string{{primary}, {backup}}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	p, err := pointer.Parse(data)
	if err != nil {
		t.Fatalf("Parse with trackers: %v", err)
	}
	if len(p.Trackers) != 2 || p.Trackers[0][0] != primary || p.Trackers[1][0] != backup {
		t.Fatalf("parsed trackers = %v, want both tiers in order", p.Trackers)
	}

	// The file resolver carries the tiers to the fetch stage (§3: pointer
	// URLs always apply to their own torrent).
	path := writeFixture(t, doc)
	resolved, err := pointer.FileResolver{Path: path}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved.Trackers) != 2 || resolved.Trackers[0][0] != primary {
		t.Fatalf("resolved trackers = %v, want the pointer's tiers", resolved.Trackers)
	}

	t.Run("refusals", func(t *testing.T) {
		testPointerTrackerRefusals(t, primary)
	})

	// The normalizer drops empty tiers and nils the whole field when nothing
	// survives, so daemon.json omits the key instead of storing emptiness.
	if got := pointer.TrackerTiers([][]string{{primary}, {}, nil}); len(got) != 1 || got[0][0] != primary {
		t.Fatalf("TrackerTiers = %v, want the one non-empty tier", got)
	}
	if got := pointer.TrackerTiers(nil); got != nil {
		t.Fatalf("TrackerTiers(nil) = %v, want nil", got)
	}
}

// testPointerTrackerRefusals covers the tracker shapes Parse must refuse.
func testPointerTrackerRefusals(t *testing.T, primary string) {
	t.Helper()
	cases := []struct {
		name     string
		trackers [][]string
		want     string
	}{
		{name: "too many tiers", trackers: manyTiers(pointer.MaxTrackers + 1), want: "exceeds limit"},
		{name: "empty tier", trackers: [][]string{{primary}, {}}, want: "empty"},
		{name: "oversized tier",
			trackers: [][]string{append([]string{primary}, manyTrackerURLs(pointer.MaxTrackers*pointer.MaxTrackers)...)},
			want:     "unreasonably large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := validPointer()
			bad.Trackers = tc.trackers
			data, err := json.Marshal(bad)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			_, err = pointer.Parse(data)
			if err == nil || !errors.Is(err, pointer.ErrBadPointer) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse trackers %v: err = %v, want ErrBadPointer mentioning %q", tc.trackers, err, tc.want)
			}
		})
	}
}

// manyTiers builds n single-URL tiers.
func manyTiers(n int) [][]string {
	tiers := make([][]string, 0, n)
	for i := 0; i < n; i++ {
		tiers = append(tiers, []string{"http://tracker.example/announce"})
	}
	return tiers
}

// manyTrackerURLs builds n URLs for one tier.
func manyTrackerURLs(n int) []string {
	urls := make([]string, 0, n)
	for i := 0; i < n; i++ {
		urls = append(urls, fmt.Sprintf("http://t%d.example/announce", i))
	}
	return urls
}
