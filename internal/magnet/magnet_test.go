// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
)

// infoHash is a syntactically valid v1 info-hash in the form publishers emit.
const infoHash = "0123456789abcdef0123456789abcdef01234567"

// base32InfoHash is the same 20 bytes encoded as base32, which clients must
// accept and normalise.
const base32InfoHash = "AERUKZ4JVPG66AJDIVTYTK6N54ASGRLH"

// repoID returns a fresh repository ID for name-related cases.
func repoID(t *testing.T) string {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("identity.Generate: %v", err)
	}
	return key.ID()
}

// TestParseValid checks the accepted forms and the normalisation they imply.
func TestParseValid(t *testing.T) {
	peer := "127.0.0.1:51413"
	id := repoID(t)
	name := magnet.SnapshotName(id, 2)
	cases := []struct {
		name      string
		uri       string
		wantHash  string
		wantName  string
		wantLen   int64
		wantPeers []string
	}{
		{
			name:      "minimum",
			uri:       "magnet:?xt=urn:btih:" + infoHash + "&x.pe=" + peer,
			wantHash:  infoHash,
			wantPeers: []string{peer},
		},
		{
			name:      "base32 xt normalises to hex",
			uri:       "magnet:?xt=urn:btih:" + strings.ToUpper(base32InfoHash) + "&x.pe=" + peer,
			wantHash:  infoHash,
			wantPeers: []string{peer},
		},
		{
			name:      "dn and xl cross-checks",
			uri:       "magnet:?xt=urn:btih:" + infoHash + "&dn=" + name + "&xl=1234&x.pe=" + peer,
			wantHash:  infoHash,
			wantName:  name,
			wantLen:   1234,
			wantPeers: []string{peer},
		},
		{
			name:      "several peers",
			uri:       "magnet:?xt=urn:btih:" + infoHash + "&x.pe=127.0.0.1:1&x.pe=127.0.0.2:2",
			wantHash:  infoHash,
			wantPeers: []string{"127.0.0.1:1", "127.0.0.2:2"},
		},
		{
			name:      "percent-encoded peer",
			uri:       "magnet:?xt=urn:btih:" + infoHash + "&x.pe=%5B%3A%3A1%5D%3A5",
			wantHash:  infoHash,
			wantPeers: []string{"[::1]:5"},
		},
		{
			// A link may name its swarm by info-hash alone and leave the peers
			// to discovery; parsing accepts it, and who to ask is decided when
			// the locator is wired up (the DHT or an explicit refusal).
			name:      "no peer hints",
			uri:       "magnet:?xt=urn:btih:" + infoHash,
			wantHash:  infoHash,
			wantPeers: nil,
		},
		{
			name:      "no peer hints with dn and xl",
			uri:       "magnet:?xt=urn:btih:" + infoHash + "&dn=" + name + "&xl=1234",
			wantHash:  infoHash,
			wantName:  name,
			wantLen:   1234,
			wantPeers: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkParsed(t, tc.uri, tc.wantHash, tc.wantName, tc.wantLen, tc.wantPeers)
		})
	}
}

// checkParsed asserts every field a parsed link must carry.
func checkParsed(t *testing.T, uri, wantHash, wantName string, wantLen int64, wantPeers []string) {
	t.Helper()
	got, err := magnet.Parse(uri)
	if err != nil {
		t.Fatalf("Parse(%q): %v", uri, err)
	}
	if got.SnapshotInfoHash != wantHash {
		t.Fatalf("info-hash = %q, want %q", got.SnapshotInfoHash, wantHash)
	}
	if got.Name != wantName {
		t.Fatalf("name = %q, want %q", got.Name, wantName)
	}
	if got.Length != wantLen {
		t.Fatalf("length = %d, want %d", got.Length, wantLen)
	}
	if strings.Join(got.Peers, ",") != strings.Join(wantPeers, ",") {
		t.Fatalf("peers = %v, want %v", got.Peers, wantPeers)
	}
}

// TestParseRejectsHostileInput is the security test for §3.2c: every malformed
// or unsupported link is refused with a message naming the problem.
func TestParseRejectsHostileInput(t *testing.T) {
	sequence := int64(2)
	id := repoID(t)
	goodName := magnet.SnapshotName(id, sequence)
	peer := "x.pe=127.0.0.1:51413"
	cases := []struct {
		name string
		uri  string
		want string
	}{
		{name: "empty", uri: "", want: "link is empty"},
		{name: "no scheme", uri: "?xt=urn:btih:" + infoHash, want: "does not start"},
		{name: "http scheme", uri: "http://example/xt=urn:btih:" + infoHash, want: "does not start"},
		{name: "no parameters", uri: "magnet:?", want: "no parameters"},
		{name: "missing xt", uri: "magnet:?" + peer, want: "expected exactly one xt"},
		{name: "two xt", uri: "magnet:?xt=urn:btih:" + infoHash + "&xt=urn:btih:" + infoHash + "&" + peer,
			want: `parameter "xt" appears 2 times`},
		{name: "btmh v2", uri: "magnet:?xt=urn:btmh:1220" + infoHash + "&" + peer, want: "not a"},
		{name: "short hash", uri: "magnet:?xt=urn:btih:0123&" + peer, want: "want 40 hex"},
		{name: "non-hex hash", uri: "magnet:?xt=urn:btih:" + strings.Repeat("z", 40) + "&" + peer,
			want: "not hexadecimal"},
		{name: "webseed parameter", uri: "magnet:?xt=urn:btih:" + infoHash + "&ws=http://example/x&" + peer,
			want: `parameter "ws" is not supported`},
		{name: "webseed parameter", uri: "magnet:?xt=urn:btih:" + infoHash + "&ws=http://example/x&" + peer,
			want: `parameter "ws" is not supported`},
		{name: "encoded key", uri: "magnet:?xt=urn:btih:" + infoHash + "&x%2Epe=127.0.0.1:1",
			want: "not supported"},
		{name: "duplicate dn", uri: "magnet:?xt=urn:btih:" + infoHash + "&dn=" + goodName + "&dn=" + goodName + "&" + peer,
			want: "appears 2 times"},
		{name: "duplicate xl", uri: "magnet:?xt=urn:btih:" + infoHash + "&xl=1&xl=2&" + peer,
			want: "appears 2 times"},
		{name: "too many trackers", uri: "magnet:?xt=urn:btih:" + infoHash + "&" + manyTrackers(magnet.MaxTrackers+1) + "&" + peer,
			want: "exceed limit"},
		{name: "trailing separator", uri: "magnet:?xt=urn:btih:" + infoHash + "&" + peer + "&",
			want: "empty query parameter"},
		{name: "wildcard peer", uri: "magnet:?xt=urn:btih:" + infoHash + "&x.pe=0.0.0.0:6881",
			want: "not dialable"},
		{name: "peer without port", uri: "magnet:?xt=urn:btih:" + infoHash + "&x.pe=127.0.0.1",
			want: "missing port"},
		{name: "peer port zero", uri: "magnet:?xt=urn:btih:" + infoHash + "&x.pe=127.0.0.1:0",
			want: "no dialable port"},
		{name: "dn traversal", uri: "magnet:?xt=urn:btih:" + infoHash + "&dn=../evil.snapshot.json&" + peer,
			want: "path separator"},
		{name: "dn wrong suffix", uri: "magnet:?xt=urn:btih:" + infoHash + "&dn=repo.snapshot&" + peer,
			want: "does not end with"},
		{name: "dn bad repository", uri: "magnet:?xt=urn:btih:" + infoHash + "&dn=notarepo.2.snapshot.json&" + peer,
			want: "invalid repository id"},
		{name: "dn zero sequence", uri: "magnet:?xt=urn:btih:" + infoHash + "&dn=" + id + ".0.snapshot.json&" + peer,
			want: "positive sequence"},
		{name: "xl zero", uri: "magnet:?xt=urn:btih:" + infoHash + "&xl=0&" + peer, want: "not a byte count"},
		{name: "xl negative", uri: "magnet:?xt=urn:btih:" + infoHash + "&xl=-5&" + peer, want: "not a byte count"},
		{name: "xl oversized", uri: "magnet:?xt=urn:btih:" + infoHash + "&xl=99999999&" + peer,
			want: "outside 1.."},
		{name: "too many peers", uri: "magnet:?xt=urn:btih:" + infoHash + "&" + manyPeers(magnet.MaxPeers+1),
			want: "exceed limit"},
		{name: "oversized link", uri: "magnet:?xt=urn:btih:" + infoHash + "&" + peer + "&x.pe=" + strings.Repeat("a", magnet.MaxURIBytes),
			want: "limit is"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := magnet.Parse(tc.uri)
			if err == nil {
				t.Fatalf("Parse(%q) accepted a hostile link: %+v", tc.uri, got)
			}
			if !errors.Is(err, magnet.ErrBadMagnet) {
				t.Fatalf("Parse(%q) error = %v, want ErrBadMagnet", tc.uri, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%q) error = %q, want it to mention %q", tc.uri, err, tc.want)
			}
		})
	}
}

// manyPeers builds n peer hints.
func manyPeers(n int) string {
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, fmt.Sprintf("x.pe=127.0.0.1:%d", 1000+i))
	}
	return strings.Join(parts, "&")
}

// manyTrackers renders n distinct, otherwise-valid tr parameters.
func manyTrackers(n int) string {
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, fmt.Sprintf("tr=http://t%d.example/announce", i))
	}
	return strings.Join(parts, "&")
}

// TestStringRoundTrip proves encode→parse is lossless and stable.
func TestStringRoundTrip(t *testing.T) {
	id := repoID(t)
	name := magnet.SnapshotName(id, 7)
	link, err := magnet.New(infoHash, name, 4096, []string{"127.0.0.1:51413", "127.0.0.1:51414"}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rendered := link.String()
	if !strings.HasPrefix(rendered, "magnet:?xt=urn:btih:"+infoHash) {
		t.Fatalf("rendered link = %q", rendered)
	}
	parsed, err := magnet.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse(%q): %v", rendered, err)
	}
	if parsed.SnapshotInfoHash != infoHash || parsed.Name != name || parsed.Length != 4096 {
		t.Fatalf("round trip lost data: %+v", parsed)
	}
	if parsed.String() != rendered {
		t.Fatalf("re-encoded link = %q, want %q", parsed.String(), rendered)
	}
}

// TestNewRejectsBadInput proves a publisher cannot emit an unusable link.
func TestNewRejectsBadInput(t *testing.T) {
	id := repoID(t)
	cases := []struct {
		name   string
		hash   string
		dn     string
		length int64
		peers  []string
	}{
		{name: "short hash", hash: "0123", peers: []string{"127.0.0.1:1"}},
		{name: "uppercase hash", hash: strings.ToUpper(infoHash), peers: []string{"127.0.0.1:1"}},
		{name: "bad name", hash: infoHash, dn: "evil", peers: []string{"127.0.0.1:1"}},
		{name: "negative length", hash: infoHash, dn: magnet.SnapshotName(id, 1), length: -1,
			peers: []string{"127.0.0.1:1"}},
		{name: "wildcard peer", hash: infoHash, dn: magnet.SnapshotName(id, 1), peers: []string{"0.0.0.0:5"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := magnet.New(tc.hash, tc.dn, tc.length, tc.peers, nil); err == nil {
				t.Fatalf("New(%q, %q, %d, %v) accepted invalid input", tc.hash, tc.dn, tc.length, tc.peers)
			}
		})
	}
}

// TestNewAcceptsPeerlessLink covers the constructor side of the peer-less link:
// a link without hints is well-formed, and round-trips without inventing peers.
func TestNewAcceptsPeerlessLink(t *testing.T) {
	id := repoID(t)
	name := magnet.SnapshotName(id, 3)
	link, err := magnet.New(infoHash, name, 4096, nil, nil)
	if err != nil {
		t.Fatalf("New with no peers: %v", err)
	}
	if len(link.Peers) != 0 {
		t.Fatalf("peers = %v, want none", link.Peers)
	}
	rendered := link.String()
	if strings.Contains(rendered, "x.pe") {
		t.Fatalf("rendered peer-less link = %q, want no x.pe parameter", rendered)
	}
	parsed, err := magnet.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse(%q): %v", rendered, err)
	}
	if parsed.String() != rendered {
		t.Fatalf("re-encoded link = %q, want %q", parsed.String(), rendered)
	}
}

// TestSnapshotNameRoundTrip covers the name schema shared by the publisher and
// the resolver.
func TestSnapshotNameRoundTrip(t *testing.T) {
	id := repoID(t)
	name := magnet.SnapshotName(id, 42)
	if !strings.HasSuffix(name, magnet.SnapshotSuffix) {
		t.Fatalf("name %q lacks the snapshot suffix", name)
	}
	gotID, gotSeq, err := magnet.SplitSnapshotName(name)
	if err != nil {
		t.Fatalf("SplitSnapshotName(%q): %v", name, err)
	}
	if gotID != id || gotSeq != 42 {
		t.Fatalf("SplitSnapshotName = (%q, %d), want (%q, 42)", gotID, gotSeq, id)
	}
	for _, bad := range []string{"", "x.json", "snapshot.json", "got1bad.1.snapshot.json", id + ".snapshot.json",
		id + ".x.snapshot.json", id + ".-1.snapshot.json"} {
		if _, _, err := magnet.SplitSnapshotName(bad); err == nil {
			t.Fatalf("SplitSnapshotName(%q) accepted an invalid name", bad)
		}
	}
}

// TestTrackerHintsRoundTrip covers the tr= parameter: reserved characters in
// tracker URLs (? and &) survive one escape cycle, duplicates collapse, an
// empty hint is dropped, and the publisher cannot emit a link whose tr= a
// parser would refuse.
func TestTrackerHintsRoundTrip(t *testing.T) {
	id := repoID(t)
	name := magnet.SnapshotName(id, 2)
	trackers := []string{
		"http://tracker.example:6969/announce",
		"https://tracker.example/announce?key=value&extra=1",
		"udp://tracker.example:6969/announce",
	}
	link, err := magnet.New(infoHash, name, 4096, nil, trackers)
	if err != nil {
		t.Fatalf("New with trackers: %v", err)
	}
	if !reflect.DeepEqual(link.Trackers, trackers) {
		t.Fatalf("New trackers = %v, want %v", link.Trackers, trackers)
	}
	rendered := link.String()
	if got := strings.Count(rendered, "&tr="); got != len(trackers) {
		t.Fatalf("rendered link carries %d tr= parameters, want %d: %q", got, len(trackers), rendered)
	}
	// The query part of the second URL must be escaped, never raw: a raw &
	// would split the parameter.
	if strings.Contains(rendered, "?key=value") {
		t.Fatalf("rendered link carries an unescaped tracker URL: %q", rendered)
	}
	parsed, err := magnet.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse(%q): %v", rendered, err)
	}
	if !reflect.DeepEqual(parsed.Trackers, trackers) {
		t.Fatalf("parsed trackers = %v, want %v", parsed.Trackers, trackers)
	}
	if parsed.String() != rendered {
		t.Fatalf("re-encoded link = %q, want %q", parsed.String(), rendered)
	}

	// Duplicates collapse and empty strings drop: one announce per URL.
	dup, err := magnet.New(infoHash, name, 4096, nil,
		append(append([]string{"", trackers[0]}, trackers[1:]...), trackers[0]))
	if err != nil {
		t.Fatalf("New with duplicate trackers: %v", err)
	}
	if !reflect.DeepEqual(dup.Trackers, trackers) {
		t.Fatalf("deduplicated trackers = %v, want %v", dup.Trackers, trackers)
	}
}
