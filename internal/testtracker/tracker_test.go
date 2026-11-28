// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testtracker

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// TestAnnounceResponseIsCompactBencoded pins the byte shape a client parses: a bencoded
// dict with a compact peer string, because that is what every client asks for and the
// encoding is hand-written here.
func TestAnnounceResponseIsCompactBencoded(t *testing.T) {
	body, err := AnnounceResponse([]string{"192.0.2.10:6881"}, true)
	if err != nil {
		t.Fatalf("AnnounceResponse: %v", err)
	}
	want := "d8:completei1e10:incompletei0e8:intervali60e5:peers6:" + string([]byte{192, 0, 2, 10, 0x1a, 0xe1}) + "e"
	if string(body) != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

// TestAnnounceResponseDictionaryForm covers the non-compact reply, which is what a client
// gets when it says compact=0, and proves both forms carry the same peer.
func TestAnnounceResponseDictionaryForm(t *testing.T) {
	body, err := AnnounceResponse([]string{"192.0.2.10:6881"}, false)
	if err != nil {
		t.Fatalf("AnnounceResponse: %v", err)
	}
	if !strings.Contains(string(body), "d2:ip10:192.0.2.104:porti6881ee") {
		t.Fatalf("dictionary peers missing from %q", body)
	}
}

// TestAnnounceRejectsUnusablePeers keeps a bad peer address from producing a tracker
// answer that no client can parse.
func TestAnnounceRejectsUnusablePeers(t *testing.T) {
	for _, peer := range []string{"not-an-address", "192.0.2.10", "example.com:6881"} {
		if _, err := AnnounceResponse([]string{peer}, true); err == nil {
			t.Fatalf("%q was accepted as a compact peer", peer)
		}
	}
}

// TestServerAnswersAnnounceWithTheSeeder is the whole point: a client that knows only a
// tracker URL must be handed the seeder.
func TestServerAnswersAnnounceWithTheSeeder(t *testing.T) {
	server := New([]string{"192.0.2.10:6881"})
	request := httptest.NewRequest(http.MethodGet, "/announce?info_hash=%01%02&peer_id=x", nil)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !bytes.Contains(recorder.Body.Bytes(), []byte{192, 0, 2, 10, 0x1a, 0xe1}) {
		t.Fatalf("response does not carry the seeder: %q", recorder.Body.String())
	}
	if server.Announces() != 1 {
		t.Fatalf("announces = %d, want 1", server.Announces())
	}

	missing := httptest.NewRequest(http.MethodGet, "/announce", nil)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, missing)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("an announce without info_hash got %d", recorder.Code)
	}
	other := httptest.NewRequest(http.MethodGet, "/", nil)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, other)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("a non-announce path got %d", recorder.Code)
	}
}

// TestRewriteKeepsTheInfoHash is the property that makes the interop test meaningful:
// the rewritten torrent must describe exactly what the seeder is serving, so its
// info-hash cannot change.
func TestRewriteKeepsTheInfoHash(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "chunk.pack.torrent")
	payload := []byte("payload bytes for the info dictionary")
	if err := writeTorrent(t, source, payload); err != nil {
		t.Fatalf("write source torrent: %v", err)
	}
	before, err := metainfo.LoadFromFile(source)
	if err != nil {
		t.Fatalf("load source: %v", err)
	}
	wantHash := before.HashInfoBytes()
	if before.Announce != "" {
		t.Fatalf("the source torrent already had an announce: %q", before.Announce)
	}

	out := filepath.Join(dir, "rewritten.torrent")
	gotHash, err := RewriteTorrent(source, out, "http://192.0.2.1:6969/announce")
	if err != nil {
		t.Fatalf("RewriteTorrent: %v", err)
	}
	if gotHash != wantHash {
		t.Fatalf("info-hash changed: %s -> %s", wantHash, gotHash)
	}
	after, err := metainfo.LoadFromFile(out)
	if err != nil {
		t.Fatalf("load rewritten: %v", err)
	}
	if after.Announce != "http://192.0.2.1:6969/announce" {
		t.Fatalf("announce = %q", after.Announce)
	}
	if after.InfoBytes == nil || !bytes.Equal(after.InfoBytes, before.InfoBytes) {
		t.Fatal("the info dictionary was re-encoded")
	}
}

// TestRewriteDirDescribesEveryTorrent covers the batch path the script uses, including
// the name each torrent's content will land under.
func TestRewriteDirDescribesEveryTorrent(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"chunk-a.pack.torrent", "chunk-b.pack.torrent"} {
		if err := writeTorrent(t, filepath.Join(dir, name), []byte("content of "+name)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write ignored: %v", err)
	}
	out := filepath.Join(dir, "out")
	rewrites, err := RewriteDir(dir, out, "http://tracker/announce")
	if err != nil {
		t.Fatalf("RewriteDir: %v", err)
	}
	if len(rewrites) != 2 {
		t.Fatalf("rewrote %d torrents, want 2", len(rewrites))
	}
	for _, rewrite := range rewrites {
		if rewrite.Name == "" || rewrite.InfoHash.IsZero() {
			t.Fatalf("incomplete rewrite: %+v", rewrite)
		}
		if _, err := os.Stat(rewrite.Path); err != nil {
			t.Fatalf("rewritten torrent missing: %v", err)
		}
	}
	if _, err := RewriteDir(t.TempDir(), filepath.Join(out, "empty"), "http://tracker/announce"); err == nil {
		t.Fatal("a directory with no torrents was accepted")
	}
}

// writeTorrent writes a single-file torrent describing payload, the way a seeder's
// sidecar torrents describe their pack: an info dictionary over one file.
func writeTorrent(t *testing.T, path string, payload []byte) error {
	t.Helper()
	info := metainfo.Info{PieceLength: 16 << 10}
	if err := info.BuildFromFilePath(writeTempFile(t, payload)); err != nil {
		return err
	}
	info.Name = filepath.Base(path)
	encoded, err := bencode.Marshal(info)
	if err != nil {
		return err
	}
	mi := metainfo.MetaInfo{InfoBytes: encoded}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return mi.Write(file)
}

func writeTempFile(t *testing.T, payload []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "content")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write content: %v", err)
	}
	return path
}
