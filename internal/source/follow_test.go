// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/source"
)

// testRepository is the identity every fixture link below carries.
func testRepository() []byte { return bytes.Repeat([]byte{9}, 32) }

// testPackedLink builds a packed link pinning one publication of the fixture repo.
func testPackedLink(t *testing.T) string {
	t.Helper()
	uri, err := packed.Link{
		RepositoryID:     identity.RepoIDFromPublic(testRepository()),
		Sequence:         2,
		SnapshotInfoHash: "b73d4b9215cf138fc16d56bae909f494df863696",
		Peers:            []string{"192.168.0.137:58540"},
	}.String()
	if err != nil {
		t.Fatalf("build packed link: %v", err)
	}
	return uri
}

// testMagnet builds a magnet link whose name carries the fixture repository.
func testMagnet(t *testing.T, name string) string {
	t.Helper()
	link, err := magnet.New("b73d4b9215cf138fc16d56bae909f494df863696", name, 801,
		[]string{"192.168.0.137:58540"}, nil)
	if err != nil {
		t.Fatalf("build magnet: %v", err)
	}
	return link.String()
}

// testTorrentFile writes a snapshot torrent document carrying the fixture repository.
func testTorrentFile(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload")
	if err := os.WriteFile(payload, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	info := metainfo.Info{PieceLength: artifact.PieceLength}
	if err := info.BuildFromFilePath(payload); err != nil {
		t.Fatalf("build info: %v", err)
	}
	info.Name = name
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("encode info: %v", err)
	}
	document := metainfo.MetaInfo{InfoBytes: infoBytes, Nodes: []metainfo.Node{"192.168.0.137:58540"}}
	var buf bytes.Buffer
	if err := document.Write(&buf); err != nil {
		t.Fatalf("encode torrent: %v", err)
	}
	path := filepath.Join(dir, "publication.torrent")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	return path
}

// testPointerFile writes a valid pointer document naming the fixture repository, the
// way `got publish` does, and returns its path.
func testPointerFile(t *testing.T) string {
	t.Helper()
	document := fmt.Sprintf(`{"format":%d,"repository":%q,"sequence":2,`+
		`"snapshot":"snapshot.json","snapshotSha256":%q,`+
		`"artifacts":[{"infoHash":%q,"torrent":"artifact.torrent"}],`+
		`"peers":["192.168.0.137:58540"]}`,
		pointer.Format, identity.RepoIDFromPublic(testRepository()),
		strings.Repeat("a", 64), "b73d4b9215cf138fc16d56bae909f494df863696")
	path := filepath.Join(t.TempDir(), "pointer.json")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	return path
}

// TestRepositoryOfReadsEveryLocatorForm proves the follow marker can be derived from
// any locator that names a repository — which is what decides whether asking for the
// newest publication is even possible.
func TestRepositoryOfReadsEveryLocatorForm(t *testing.T) {
	repoID := identity.RepoIDFromPublic(testRepository())
	name := repoID + ".2" + magnet.SnapshotSuffix
	cases := []struct {
		label   string
		locator string
		want    string
	}{
		{label: "packed link", locator: testPackedLink(t), want: repoID},
		{label: "magnet link", locator: testMagnet(t, name), want: repoID},
		{label: "magnet without a name", locator: "magnet:?xt=urn:btih:b73d4b9215cf138fc16d56bae909f494df863696&x.pe=192.168.0.137:58540", want: ""},
		{label: "torrent file", locator: testTorrentFile(t, name), want: repoID},
		{label: "repository id", locator: repoID, want: repoID},
		{label: "with the remote prefix", locator: "got::" + repoID, want: repoID},
		{label: "with the follow marker", locator: source.FollowPrefix + repoID, want: repoID},
		{label: "pointer file", locator: testPointerFile(t), want: repoID},
		{label: "pointer file with the file scheme", locator: "file:" + testPointerFile(t), want: repoID},
		{label: "a path that is not a pointer", locator: "/tmp/not-a-pointer.json", want: ""},
		{label: "empty", locator: "", want: ""},
		{label: "foreign name", locator: "magnet:?xt=urn:btih:b73d4b9215cf138fc16d56bae909f494df863696&dn=holiday.tar&xl=801", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if got := source.RepositoryOf(tc.locator); got != tc.want {
				t.Fatalf("RepositoryOf(%q) = %q, want %q", tc.locator, got, tc.want)
			}
		})
	}
}

// TestPeersOfKeepsThePublishersAddress proves the pin's peer hints survive into name
// resolution: the DHT can only advertise the address it sees from outside, which on a
// LAN is usually not the one another machine can dial.
func TestPeersOfKeepsThePublishersAddress(t *testing.T) {
	repoID := identity.RepoIDFromPublic(testRepository())
	cases := []struct {
		label     string
		locator   string
		wantPeers int
	}{
		{label: "packed link", locator: testPackedLink(t), wantPeers: 1},
		{label: "magnet link", locator: testMagnet(t, repoID+".2"+magnet.SnapshotSuffix), wantPeers: 1},
		{label: "torrent file", locator: testTorrentFile(t, repoID+".2"+magnet.SnapshotSuffix), wantPeers: 1},
		{label: "repository id", locator: repoID, wantPeers: 0},
		{label: "pointer file", locator: testPointerFile(t), wantPeers: 1},
		{label: "missing pointer file", locator: "/tmp/not-a-pointer.json", wantPeers: 0},
		{label: "damaged packed link", locator: "gotp1:!!!!", wantPeers: 0},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			peers := source.PeersOf(tc.locator)
			if len(peers) != tc.wantPeers {
				t.Fatalf("PeersOf(%q) = %v, want %d hints", tc.locator, peers, tc.wantPeers)
			}
			for _, peer := range peers {
				if peer != "192.168.0.137:58540" {
					t.Fatalf("hint %q, want the document's address", peer)
				}
			}
		})
	}
}

// TestFollowWithoutARepositoryKeepsThePin proves the marker degrades instead of
// failing: a locator that names no repository has no newest publication to ask for, so
// the pin is what resolves. It also proves `follow:` is not silently dropped.
func TestFollowWithoutARepositoryKeepsThePin(t *testing.T) {
	dir := t.TempDir()
	pointerPath := filepath.Join(dir, "pointer.json")
	if err := os.WriteFile(pointerPath, []byte("{}"), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	resolved, err := source.For(source.FollowPrefix+pointerPath, dir, 0, nil)
	if err != nil {
		t.Fatalf("For(follow: <pointer>): %v", err)
	}
	if _, ok := resolved.(interface{ Peers() []string }); ok {
		t.Fatal("a pointer file was wrapped as a following source, but it names no repository")
	}
}

// TestFollowOnARepositoryKeepsBothHalves proves the composite source is built when a
// locator names a repository: it then reports the pin's hints and says "follow" when
// asked where it came from, which is what a clone URL records.
func TestFollowOnARepositoryKeepsBothHalves(t *testing.T) {
	cacheRoot := t.TempDir()
	link := testPackedLink(t)
	resolved, err := source.For(source.FollowPrefix+link, cacheRoot, 0, func(string) {})
	if err != nil {
		t.Fatalf("For(follow: <packed>): %v", err)
	}
	defer closeSource(t, resolved)
	hinted, ok := resolved.(interface{ Peers() []string })
	if !ok {
		t.Fatalf("%T reports no peer hints, so name resolution would lose the LAN address", resolved)
	}
	if len(hinted.Peers()) != 1 {
		t.Fatalf("hints %v, want the packed link's peer", hinted.Peers())
	}
	named, ok := resolved.(interface{ String() string })
	if !ok {
		t.Fatalf("%T renders no location", resolved)
	}
	want := source.FollowPrefix + identity.RepoIDFromPublic(testRepository())
	if named.String() != want {
		t.Fatalf("location %q, want %q", named.String(), want)
	}
}

// TestFollowWrapsAPointerFile proves the pointer form follows too. A pointer names the
// repository in its own document, so a clone can record "follow this repository" even
// though the locator is a path — without this, a pointer clone could never move past the
// publication it was handed.
func TestFollowWrapsAPointerFile(t *testing.T) {
	path := testPointerFile(t)
	resolved, err := source.For(source.FollowPrefix+path, t.TempDir(), 0, func(string) {})
	if err != nil {
		t.Fatalf("For(follow: <pointer>): %v", err)
	}
	defer closeSource(t, resolved)
	hinted, ok := resolved.(interface{ Peers() []string })
	if !ok {
		t.Fatalf("%T reports no peer hints, so name resolution would lose the pointer's address", resolved)
	}
	if len(hinted.Peers()) != 1 {
		t.Fatalf("hints %v, want the pointer's peer", hinted.Peers())
	}
	want := source.FollowPrefix + identity.RepoIDFromPublic(testRepository())
	named, ok := resolved.(interface{ String() string })
	if !ok {
		t.Fatalf("%T renders no location", resolved)
	}
	if named.String() != want {
		t.Fatalf("location %q, want %q", named.String(), want)
	}
}

// TestFollowWarnsWhenDiscoveryCannotStart proves the other half of the contract: silence
// is for a run that never asked for the network, and a discovery attempt that fails is
// reported once, naming the fallback. Otherwise a user whose publisher moved on would see
// an old checkout with no explanation.
func TestFollowWarnsWhenDiscoveryCannotStart(t *testing.T) {
	// Discovery is requested, and the listen address it needs cannot be bound, so the
	// resolver fails before any query: this is the availability case, not the
	// configuration case.
	t.Setenv("GOT_DHT", "on")
	t.Setenv("GOT_DHT_LISTEN", "127.0.0.1:not-a-port")
	link := testPackedLink(t)
	var warned []string
	resolved, err := source.For(source.FollowPrefix+link, t.TempDir(), 0, func(line string) {
		warned = append(warned, line)
	})
	if err != nil {
		t.Fatalf("For(follow: <packed>) must degrade, not fail: %v", err)
	}
	defer closeSource(t, resolved)
	if len(warned) != 1 || !strings.Contains(warned[0], "using the publication the origin pins") {
		t.Fatalf("warnings %v, want exactly one line naming the pinned fallback", warned)
	}
}

// TestForRejectsAnEmptyFollowTarget proves a bare marker is a locator error, not a
// path that gets opened: the empty locator message has to win.
func TestForRejectsAnEmptyFollowTarget(t *testing.T) {
	if _, err := source.For(source.FollowPrefix, t.TempDir(), 0, nil); err == nil {
		t.Fatal("For(\"follow:\") accepted an empty target")
	}
}

// closeSource releases a resolver the way the CLI does.
func closeSource(t *testing.T, resolved any) {
	t.Helper()
	if closer, ok := resolved.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}

// TestFollowDegradesWhenDiscoveryIsOff proves following is an improvement, not a
// requirement: with discovery disabled the pin is a complete locator, so a pull that
// asked to follow still reaches the publication the origin names instead of failing.
// It says nothing about it either: the user asked for no network, and warning on every
// offline pull would train them to ignore warnings.
func TestFollowDegradesWhenDiscoveryIsOff(t *testing.T) {
	t.Setenv("GOT_DHT", "off")
	link := testPackedLink(t)
	var warned []string
	resolved, err := source.For(source.FollowPrefix+link, t.TempDir(), 0, func(line string) {
		warned = append(warned, line)
	})
	if err != nil {
		t.Fatalf("For(follow: <packed>) with discovery off: %v", err)
	}
	defer closeSource(t, resolved)
	if len(warned) != 0 {
		t.Fatalf("warnings %v, want none: a deliberate offline run is not a failure", warned)
	}
	named, ok := resolved.(interface{ String() string })
	if !ok {
		t.Fatalf("%T renders no location", resolved)
	}
	// The fallback is the pin itself, so its location is the link and not a name.
	if named.String() != link {
		t.Fatalf("location %q, want the pinned link %q", named.String(), link)
	}
}
