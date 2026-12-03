// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package packed_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
)

// newKey mints a throwaway got2 repository identity.
func newKey(t *testing.T) *identity.Key {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func sampleLink(t *testing.T) packed.Link {
	t.Helper()
	return packed.Link{
		RepositoryID:     newKey(t).ID(),
		Sequence:         7,
		SnapshotInfoHash: "c8fd1a5885a5f250f616b6d4ee04b6fca72064b6",
		Peers:            []string{"192.168.0.137:58065"},
	}
}

// TestPackRoundTrips is the contract of the wire format: what goes in comes out,
// with the repository ID reconstructed from the key it carried.
func TestPackRoundTrips(t *testing.T) {
	link := sampleLink(t)
	uri, err := link.String()
	if err != nil {
		t.Fatalf("String: %v", err)
	}
	parsed, err := packed.Parse(uri)
	if err != nil {
		t.Fatalf("Parse(%q): %v", uri, err)
	}
	if parsed.RepositoryID != link.RepositoryID {
		t.Fatal("parsed repository identity differs from the published identity")
	}
	if parsed.Sequence != link.Sequence {
		t.Fatalf("sequence %d, want %d", parsed.Sequence, link.Sequence)
	}
	if parsed.SnapshotInfoHash != link.SnapshotInfoHash {
		t.Fatalf("info-hash %q, want %q", parsed.SnapshotInfoHash, link.SnapshotInfoHash)
	}
	if len(parsed.Peers) != 1 || parsed.Peers[0] != link.Peers[0] {
		t.Fatalf("peers %v, want %v", parsed.Peers, link.Peers)
	}
	// The repository ID must be the one the key encodes, or a consumer would file
	// the cache under the wrong identity.
	if parsed.Repository() != link.Repository() {
		t.Fatalf("repository %q, want %q", parsed.Repository(), link.Repository())
	}
	// Rendering a parsed link is stable, so a link can be re-shared unchanged.
	again, err := parsed.String()
	if err != nil {
		t.Fatalf("String: %v", err)
	}
	if again != uri {
		t.Fatalf("round trip changed the link:\n%s\n%s", uri, again)
	}
}

func TestLegacyPackRoundTripsWithoutChangingPrefix(t *testing.T) {
	link := sampleLink(t)
	link.RepositoryID = identity.RepoIDFromPublic(make(ed25519.PublicKey, ed25519.PublicKeySize))
	uri, err := link.String()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, packed.LegacyPrefix) || strings.HasPrefix(uri, packed.Prefix) {
		t.Fatalf("legacy URI %q did not retain gotp1", uri)
	}
	parsed, err := packed.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.RepositoryID != link.RepositoryID {
		t.Fatalf("legacy repository = %q, want %q", parsed.RepositoryID, link.RepositoryID)
	}
}

// TestPackIsShort is the whole point of the format: a publication has to fit in a
// chat message. The bound is deliberately tight so a regression that reintroduces
// JSON, hex addresses or gzip fails here.
func TestPackIsShort(t *testing.T) {
	link := sampleLink(t)
	uri, err := link.String()
	if err != nil {
		t.Fatalf("String: %v", err)
	}
	const limit = 160
	if len(uri) > limit {
		t.Fatalf("packed link is %d characters, want at most %d:\n%s", len(uri), limit, uri)
	}
	// The alternatives measured on the same publication: gzip of the pointer JSON,
	// and the magnet link the publisher prints today.
	magnetURI, err := link.Magnet()
	if err != nil {
		t.Fatalf("Magnet: %v", err)
	}
	if len(uri) >= len(magnetURI) {
		t.Fatalf("packed link (%d) is not shorter than the magnet link (%d)", len(uri), len(magnetURI))
	}
	t.Logf("packed %d chars, magnet %d chars", len(uri), len(magnetURI))
}

// TestPackCarriesPeerKinds proves every address form survives the trip, because a
// link is shared between machines that may only have an IPv6 or a DNS name.
func TestPackCarriesPeerKinds(t *testing.T) {
	link := sampleLink(t)
	link.Peers = []string{"192.168.0.137:58065", "[2001:db8::1]:6881", "seed.example.com:6881"}
	uri, err := link.String()
	if err != nil {
		t.Fatalf("String: %v", err)
	}
	parsed, err := packed.Parse(uri)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{"192.168.0.137:58065", "[2001:db8::1]:6881", "seed.example.com:6881"}
	if strings.Join(parsed.Peers, ",") != strings.Join(want, ",") {
		t.Fatalf("peers %v, want %v", parsed.Peers, want)
	}
}

// TestPackExpandsToTheMagnetPath proves the link is not a second fetch protocol:
// it expands to the magnet the consumer already verifies, naming the snapshot and
// the sequence it pins.
func TestPackExpandsToTheMagnetPath(t *testing.T) {
	link := sampleLink(t)
	uri, err := link.Magnet()
	if err != nil {
		t.Fatalf("Magnet: %v", err)
	}
	parsed, err := magnet.Parse(uri)
	if err != nil {
		t.Fatalf("the expanded magnet is not a valid link: %v", err)
	}
	if parsed.SnapshotInfoHash != link.SnapshotInfoHash {
		t.Fatalf("magnet names %q, want %q", parsed.SnapshotInfoHash, link.SnapshotInfoHash)
	}
	// The name carries the identity and the pinned sequence, which is what makes a
	// packed link stricter than a bare magnet.
	if parsed.Name != link.Name() {
		t.Fatalf("magnet name %q, want %q", parsed.Name, link.Name())
	}
	repository, sequence, err := magnet.SplitSnapshotName(parsed.Name)
	if err != nil {
		t.Fatalf("SplitSnapshotName: %v", err)
	}
	if repository != link.Repository() || sequence != link.Sequence {
		t.Fatalf("name says %s at %d, want %s at %d", repository, sequence, link.Repository(), link.Sequence)
	}
}

// TestParseRejectsBadLinks is the hostile-input table: a link arrives from a chat
// message, so everything about it is untrusted.
func TestParseRejectsBadLinks(t *testing.T) {
	link := sampleLink(t)
	good, err := link.String()
	if err != nil {
		t.Fatalf("String: %v", err)
	}
	body := strings.TrimPrefix(good, packed.Prefix)
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	encode := func(b []byte) string {
		return packed.Prefix + base64.RawURLEncoding.EncodeToString(b)
	}
	cases := []struct {
		name string
		uri  string
		want string
	}{
		{name: "empty", uri: "", want: "does not start with"},
		{name: "wrong prefix", uri: "gotp3:" + body, want: "does not start with"},
		{name: "prefix format mismatch", uri: packed.LegacyPrefix + body, want: "format"},
		{name: "magnet", uri: "magnet:?xt=urn:btih:" + link.SnapshotInfoHash, want: "does not start with"},
		{name: "not base64", uri: packed.Prefix + "!!!!", want: "invalid packed link"},
		{name: "truncated", uri: encode(raw[:len(raw)-3]), want: "truncated"},
		{name: "trailing bytes", uri: encode(append(append([]byte(nil), raw...), 0)), want: "trailing bytes"},
		{name: "wrong format", uri: encode(append([]byte{FormatPlusOne}, raw[1:]...)), want: "format"},
		{name: "sequence zero", uri: encode(setSequence(raw, 0)), want: "must be positive"},
		{name: "peer port zero", uri: encode(setPort(raw, 0)), want: "port 0"},
		{name: "unknown peer kind", uri: encode(setPeerKind(raw, 9)), want: "unknown peer kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := packed.Parse(tc.uri); err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.uri)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// FormatPlusOne is a version this build does not write.
const FormatPlusOne = packed.Format + 1

// setSequence rewrites the varint sequence that follows the version byte and the
// 80-byte got2 identity payload.
func setSequence(raw []byte, value byte) []byte {
	out := append([]byte(nil), raw...)
	out[1+identity.V2IDPayloadSize] = value
	return out
}

// setPort rewrites the last two bytes, which hold the first peer's port.
func setPort(raw []byte, value uint16) []byte {
	out := append([]byte(nil), raw...)
	out[len(out)-2] = byte(value >> 8)
	out[len(out)-1] = byte(value)
	return out
}

// setPeerKind rewrites the kind byte of the first peer entry, which follows the
// version, the key, the sequence, the info-hash and the peer count.
func setPeerKind(raw []byte, kind byte) []byte {
	out := append([]byte(nil), raw...)
	out[1+identity.V2IDPayloadSize+1+20+1] = kind
	return out
}
