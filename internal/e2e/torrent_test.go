// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

// magnetFromTorrent parses the link a `.torrent` document expands to.
func magnetFromTorrent(t *testing.T, path string) (magnet.Link, error) {
	t.Helper()
	file, err := torrentfile.Read(path)
	if err != nil {
		return magnet.Link{}, err
	}
	uri, err := file.Magnet()
	if err != nil {
		return magnet.Link{}, err
	}
	link, err := magnet.Parse(uri)
	if err != nil {
		return magnet.Link{}, err
	}
	return *link, nil
}

// TestE2ECloneFromTorrentFile proves a `.torrent` document is a locator like any
// other: a publisher that ran `got publish --torrent repo.torrent` can hand the file
// over, and the receiver clones from it with nothing but got on PATH.
//
// The file carries the info-hash and the publisher's addresses, so it needs no
// discovery — but it is still only a hint, which is why the same verification runs.
func TestE2ECloneFromTorrentFile(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	result := h.publish()

	if result.TorrentPath == "" {
		t.Fatal("publish wrote no torrent file")
	}
	if _, err := os.Stat(result.TorrentPath); err != nil {
		t.Fatalf("torrent file `publish` reported is missing: %v", err)
	}

	cloneDir := filepath.Join(h.root, "torrent-clone")
	out, err := runGot(t, gotOnlyEnv(h.cache), "clone", "--torrent", result.TorrentPath, cloneDir)
	if err != nil {
		t.Fatalf("got clone --torrent: %v\n%s", err, out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != result.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want the published head %s", head, result.Snapshot.Head.OID)
	}
	if status := strings.TrimSpace(h.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree is dirty after cloning a torrent file:\n%s", status)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")

	// The origin is the link the file names, marked to follow, not the file's path: a path
	// is local to the machine that received it, while the link keeps working everywhere.
	origin := strings.TrimSpace(h.mustGit(cloneDir, "config", "--get", "remote.origin.url"))
	if want := "got::follow:" + result.Magnet; origin != want {
		t.Fatalf("origin is %q, want the magnet link %q", origin, want)
	}
}

// TestE2ECloneFromTorrentFilePositional proves the file works as the first argument
// too, the way a link does: a user downloads a `.torrent` and pastes its path.
func TestE2ECloneFromTorrentFilePositional(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	result := h.publish()

	cloneDir := filepath.Join(h.root, "torrent-positional")
	out, err := runGot(t, gotOnlyEnv(h.cache), "clone", result.TorrentPath, cloneDir)
	if err != nil {
		t.Fatalf("got clone <file.torrent>: %v\n%s", err, out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != result.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want the published head %s", head, result.Snapshot.Head.OID)
	}
}

// TestE2EPullFromTorrentFile proves a torrent file is a usable update locator: after
// a new publication the receiver advances by being handed the new file, with no git
// binary involved.
func TestE2EPullFromTorrentFile(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := h.publish()

	cloneDir := filepath.Join(h.root, "torrent-pull")
	env := gotOnlyEnv(h.cache)
	if out, err := runGot(t, env, "clone", "--torrent", first.TorrentPath, cloneDir); err != nil {
		t.Fatalf("got clone --torrent: %v\n%s", err, out)
	}
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := h.publish()

	out, err := runGot(t, env, "pull", "--repo", cloneDir, "--torrent", second.TorrentPath)
	if err != nil {
		t.Fatalf("got pull --torrent: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("pull from a torrent file did not bring the new file: %v", err)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != second.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want the second publication %s", head, second.Snapshot.Head.OID)
	}
}

// TestE2EResolveFromTorrentFile proves the read-only command understands the file
// too: it prints the same verified snapshot a pointer or link would.
func TestE2EResolveFromTorrentFile(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	result := h.publish()

	out, err := runGot(t, gotOnlyEnv(h.cache), "resolve", "--torrent", result.TorrentPath)
	if err != nil {
		t.Fatalf("got resolve --torrent: %v\n%s", err, out)
	}
	for _, want := range []string{
		"repository " + result.Repository,
		"digest " + result.Digest,
		"head " + result.Snapshot.Head.Ref + " " + result.Snapshot.Head.OID,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("resolve output is missing %q:\n%s", want, out)
		}
	}
}

// TestE2ETorrentFileNamesTheSamePublication proves the three hand-over forms of one
// publication describe the same bytes: the magnet link `publish` printed and the
// magnet link the torrent file expands to agree on info-hash, name, length and peers.
// A receiver that verifies the snapshot cannot be fooled into a different publication
// by being handed a file instead of a link.
func TestE2ETorrentFileNamesTheSamePublication(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	result := h.publish()

	fromFile, err := magnetFromTorrent(t, result.TorrentPath)
	if err != nil {
		t.Fatalf("read torrent file: %v", err)
	}
	fromPublish, err := magnet.Parse(result.Magnet)
	if err != nil {
		t.Fatalf("parse published magnet: %v", err)
	}
	if fromFile.SnapshotInfoHash != fromPublish.SnapshotInfoHash {
		t.Fatalf("file names %s, the published link names %s",
			fromFile.SnapshotInfoHash, fromPublish.SnapshotInfoHash)
	}
	if fromFile.Name != fromPublish.Name {
		t.Fatalf("file names %q, the published link names %q", fromFile.Name, fromPublish.Name)
	}
	if fromFile.Length != fromPublish.Length {
		t.Fatalf("file says %d bytes, the published link says %d", fromFile.Length, fromPublish.Length)
	}
	if strings.Join(fromFile.Peers, ",") != strings.Join(fromPublish.Peers, ",") {
		t.Fatalf("file peers %v, published peers %v", fromFile.Peers, fromPublish.Peers)
	}
}
