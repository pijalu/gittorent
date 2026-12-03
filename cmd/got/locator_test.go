// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/source"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

// testPackedLink builds a valid packed link for the wiring tests, so they exercise
// the same parsing a user's pasted link goes through.
func testPackedLink(t *testing.T) string {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	uri, err := packed.Link{
		RepositoryID:     key.ID(),
		Sequence:         3,
		SnapshotInfoHash: "c8fd1a5885a5f250f616b6d4ee04b6fca72064b6",
		Peers:            []string{"192.168.0.137:58065"},
	}.String()
	if err != nil {
		t.Fatalf("build packed link: %v", err)
	}
	return uri
}

func testRepositoryID(t *testing.T) string {
	t.Helper()
	id, err := identity.RepoIDFromPayload(make([]byte, identity.IDPayloadSize))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestPositionalLocatorLiftsEveryForm proves a locator pasted as the first
// argument reaches the same slot its flag would: a user copies a link out of a chat
// message and runs `got clone <paste> DIR`, so the paste must not be read as a
// directory name.
func TestPositionalLocatorLiftsEveryForm(t *testing.T) {
	link := testPackedLink(t)
	magnetURI := "magnet:?xt=urn:btih:c8fd1a5885a5f250f616b6d4ee04b6fca72064b6&x.pe=127.0.0.1:6881"
	repoID := testRepositoryID(t)
	torrentPath := "/tmp/publication.torrent"

	type slots struct {
		Lifted locators
		Rest   []string
	}
	cases := []struct {
		name  string
		first string
		want  slots
	}{
		{name: "packed", first: link, want: slots{locators{packed: link}, []string{"DIR"}}},
		{name: "magnet", first: magnetURI, want: slots{locators{magnet: magnetURI}, []string{"DIR"}}},
		{name: "repository id", first: repoID, want: slots{locators{repoID: repoID}, []string{"DIR"}}},
		{name: "torrent file", first: torrentPath, want: slots{locators{torrent: torrentPath}, []string{"DIR"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lifted, rest := locators{}.lifted([]string{tc.first, "DIR"})
			got := slots{Lifted: lifted, Rest: rest}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("slots = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestPositionalLocatorKeepsFlagsWinning proves an explicit flag is not overridden
// by a leading argument: the flag is what the user typed last, and guessing would
// silently fetch something else.
func TestPositionalLocatorKeepsFlagsWinning(t *testing.T) {
	link := testPackedLink(t)
	magnetURI := "magnet:?xt=urn:btih:c8fd1a5885a5f250f616b6d4ee04b6fca72064b6&x.pe=127.0.0.1:6881"
	lifted, rest := locators{magnet: magnetURI}.lifted([]string{link, "DIR"})
	if lifted.packed != "" {
		t.Fatalf("positional packed link %q was accepted beside --magnet", lifted.packed)
	}
	if lifted.magnet == "" {
		t.Fatal("--magnet was cleared by a positional argument")
	}
	if strings.Join(rest, ",") != link+",DIR" {
		t.Fatalf("rest %v, want the positional link kept as a target", rest)
	}
}

// TestLocationForPackedCanonicalises proves a pasted link is re-rendered, so what a
// clone records as its origin is the canonical link and not the whitespace a chat
// client added.
func TestLocationForPackedCanonicalises(t *testing.T) {
	link := testPackedLink(t)
	location, err := locators{packed: "  " + link + "  "}.location()
	if err != nil {
		t.Fatalf("location: %v", err)
	}
	if location != link {
		t.Fatalf("location %q, want the canonical link %q", location, link)
	}
}

// TestLocationForRejectsBadPackedLinks proves a damaged paste fails with a reason
// instead of being fetched as if it were a path.
func TestLocationForRejectsBadPackedLinks(t *testing.T) {
	link := testPackedLink(t)
	for _, bad := range []string{"gotp1:", "gotp1:!!!!", link[:len(link)-4], "gotp3:" + strings.TrimPrefix(link, packed.Prefix)} {
		if _, err := (locators{packed: bad}).location(); err == nil {
			t.Fatalf("location accepted %q", bad)
		} else if !strings.Contains(err.Error(), "packed link") {
			t.Fatalf("error %q does not name the packed link", err)
		}
	}
}

// TestLocationForRefusesTwoLocators proves the one-locator rule counts every form,
// so a caller cannot get two answers to "where from".
func TestLocationForRefusesTwoLocators(t *testing.T) {
	link := testPackedLink(t)
	_, err := locators{pointer: "/tmp/pointer.json", packed: link}.location()
	if err == nil {
		t.Fatal("location accepted a pointer file and a packed link")
	}
	if !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("error %q does not explain the one-locator rule", err)
	}
}

// TestLocationForTorrentFileNamesTheLink proves a torrent file is read and replaced
// by the magnet link it names: the path is local to the machine that received the
// file, while the link is what a clone can record and re-resolve elsewhere.
func TestLocationForTorrentFileNamesTheLink(t *testing.T) {
	path := writeTestTorrent(t)
	location, err := locators{torrent: path}.location()
	if err != nil {
		t.Fatalf("location: %v", err)
	}
	file, err := torrentfile.Read(path)
	if err != nil {
		t.Fatalf("read torrent: %v", err)
	}
	want, err := file.Magnet()
	if err != nil {
		t.Fatalf("render magnet: %v", err)
	}
	if location != want {
		t.Fatalf("location %q, want the document's own link %q", location, want)
	}
	if !strings.Contains(location, "x.pe=192.168.0.137:58065") {
		t.Fatalf("location %q does not carry the document's peer hint", location)
	}
}

// writeTestTorrent writes a minimal but valid snapshot torrent with one `nodes`
// hint, which is exactly what `got publish --torrent` produces.
func writeTestTorrent(t *testing.T) string {
	t.Helper()
	data := []byte("{}\n")
	payload := filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(payload, data, 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	info := metainfo.Info{PieceLength: artifact.PieceLength}
	if err := info.BuildFromFilePath(payload); err != nil {
		t.Fatalf("build torrent info: %v", err)
	}
	info.Name = testRepositoryID(t) + ".7.snapshot.json"
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("encode info: %v", err)
	}
	document := metainfo.MetaInfo{InfoBytes: infoBytes, Nodes: []metainfo.Node{"192.168.0.137:58065"}}
	var buf bytes.Buffer
	if err := document.Write(&buf); err != nil {
		t.Fatalf("encode torrent: %v", err)
	}
	path := filepath.Join(t.TempDir(), "publication.torrent")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	return path
}

// TestLocationForRejectsBadTorrentFiles proves a document that is not a published
// snapshot is refused with a reason, not fetched.
func TestLocationForRejectsBadTorrentFiles(t *testing.T) {
	dir := t.TempDir()
	notATorrent := filepath.Join(dir, "junk.torrent")
	if err := os.WriteFile(notATorrent, []byte("not bencode"), 0o600); err != nil {
		t.Fatalf("write junk torrent: %v", err)
	}
	if _, err := (locators{torrent: notATorrent}).location(); err == nil {
		t.Fatal("location accepted a file that is not a torrent")
	}
	if _, err := (locators{torrent: filepath.Join(dir, "missing.torrent")}).location(); err == nil {
		t.Fatal("location accepted a path that does not exist")
	}
}

// TestPackedSourceKeepsTheShortOrigin proves a clone records the packed link it was
// given rather than the magnet it expands to: the origin URL is what a later
// `got pull` re-resolves and what a user reads when something fails.
func TestPackedSourceKeepsTheShortOrigin(t *testing.T) {
	link := testPackedLink(t)
	source, err := resolverForLocation(link, &dhtFlags{}, 0)
	if err != nil {
		t.Fatalf("resolverForLocation: %v", err)
	}
	named, ok := source.(interface{ String() string })
	if !ok {
		t.Fatalf("%T does not render a location", source)
	}
	if named.String() != link {
		t.Fatalf("source location %q, want %q", named.String(), link)
	}
}

// TestPositionalPointerFileWithAGot1NameLiftsToThePointerSlot proves the disk wins
// in the CLI too: a pointer document saved as `got1pub.json` and pasted as the
// first argument is lifted into the pointer slot, not into the repository-ID slot
// its prefix used to claim. location() absolutises the path, so the clone records
// where the file is.
func TestPositionalPointerFileWithAGot1NameLiftsToThePointerSlot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "got1pub.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	lifted, rest := locators{}.lifted([]string{"got1pub.json", "DIR"})
	if lifted.pointer != "got1pub.json" {
		t.Fatalf("pointer slot %q, want the file that exists", lifted.pointer)
	}
	if lifted.repoID != "" {
		t.Fatalf("repository id slot %q, want it empty", lifted.repoID)
	}
	if strings.Join(rest, ",") != "DIR" {
		t.Fatalf("rest %v, want the target directory kept", rest)
	}
	location, err := lifted.location()
	if err != nil {
		t.Fatalf("location: %v", err)
	}
	if want := filepath.Join(dir, "got1pub.json"); location != want {
		t.Fatalf("location %q, want the absolute path %q", location, want)
	}
}

// TestResolverForLocationRefusesAGot1StringThatIsNeither proves the CLI refuses a
// malformed `got1…` payload with the shape it should have had, instead of starting
// a DHT node to search for a key that cannot exist.
func TestResolverForLocationRefusesAGot1StringThatIsNeither(t *testing.T) {
	for _, bad := range []string{"got1oops.json", "got1"} {
		if _, err := resolverForLocation(bad, &dhtFlags{}, 0); err == nil {
			t.Fatalf("resolverForLocation(%q) was accepted", bad)
		} else if !strings.Contains(err.Error(), "128 base32") {
			t.Fatalf("error %q does not state the expected shape", err)
		}
	}
}

// TestFollowOriginMarksPinsOnly proves the origin a clone records follows the newest
// publication exactly when there is something to follow by name: a pin gains the
// marker, a bare repository ID already follows, and a pointer file names no repository
// at all so it is left alone.
func TestFollowOriginMarksPinsOnly(t *testing.T) {
	link := testPackedLink(t)
	repoID := testRepositoryID(t)
	magnetURI := "magnet:?xt=urn:btih:c8fd1a5885a5f250f616b6d4ee04b6fca72064b6&dn=" +
		repoID + ".7.snapshot.json&xl=801&x.pe=127.0.0.1:6881"
	torrentPath := writeTestTorrent(t)

	cases := []struct {
		name     string
		location string
		want     string
	}{
		{name: "packed link is a pin", location: link, want: source.FollowPrefix + link},
		{name: "magnet link is a pin", location: magnetURI, want: source.FollowPrefix + magnetURI},
		{name: "repository id already follows", location: repoID, want: repoID},
		{name: "pointer file names no repository", location: "/tmp/pointer.json", want: "/tmp/pointer.json"},
		{name: "torrent path names a repository", location: torrentPath, want: source.FollowPrefix + torrentPath},
		{name: "already marked", location: source.FollowPrefix + link, want: source.FollowPrefix + link},
		{name: "remote prefix is preserved", location: "got::" + link, want: source.FollowPrefix + "got::" + link},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := followOrigin(tc.location); got != tc.want {
				t.Fatalf("followOrigin(%q) = %q, want %q", tc.location, got, tc.want)
			}
		})
	}
}
