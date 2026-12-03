// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/packed"
)

// TestE2ECloneFromPackedLink is the acceptance test for the short shareable form: a
// publication reduced to about 160 characters is enough to clone it, verify it and
// record where it came from — with nothing but got's own binaries on PATH.
//
// The link is what a person pastes into a chat message, so it has to carry the
// identity, the pinned sequence and the peers, and nothing may need editing to work.
func TestE2ECloneFromPackedLink(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	result := h.publish()

	if result.Packed == "" {
		t.Fatal("publish produced no packed link")
	}
	link, err := packed.Parse(result.Packed)
	if err != nil {
		t.Fatalf("publish printed an unusable packed link: %v", err)
	}
	if link.Repository() != result.Repository {
		t.Fatalf("packed link names %s, want %s", link.Repository(), result.Repository)
	}
	if link.Sequence != result.Sequence {
		t.Fatalf("packed link pins sequence %d, want %d", link.Sequence, result.Sequence)
	}
	if len(link.Peers) == 0 {
		t.Fatal("packed link lists no peers, so nobody could fetch it")
	}
	// Got2 carries an 80-byte identity payload instead of got1's 32-byte key.
	// Keep the same tight 160-character bound as the packed-format unit test.
	const maxLength = 160
	if len(result.Packed) > maxLength {
		t.Fatalf("packed link is %d characters, want at most %d:\n%s", len(result.Packed), maxLength, result.Packed)
	}

	cloneDir := filepath.Join(h.root, "packed-clone")
	out, err := runGot(t, gotOnlyEnv(h.cache), "clone", result.Packed, cloneDir)
	if err != nil {
		t.Fatalf("got clone from a packed link: %v\n%s", err, out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != result.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want the published head %s", head, result.Snapshot.Head.OID)
	}
	if status := strings.TrimSpace(h.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree is dirty after cloning a packed link:\n%s", status)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")

	// The origin must be the packed link, marked to follow: that is what a later `got
	// pull` re-resolves, and what a user reads when it fails. The clone itself used the
	// pin, so the checkout is exactly the publication that was shared.
	origin := strings.TrimSpace(h.mustGit(cloneDir, "config", "--get", "remote.origin.url"))
	want := "got::follow:" + result.Packed
	if origin != want {
		t.Fatalf("origin is %q, want %q", origin, want)
	}
}

// TestE2EPullFromPackedLinkOrigin proves the recorded origin is usable, not just
// correct: a clone made from a packed link updates itself after a new publication.
func TestE2EPullFromPackedLinkOrigin(t *testing.T) {
	h := newHarness(t)
	first := h.publish()
	cloneDir := filepath.Join(h.root, "packed-pull")
	env := gotOnlyEnv(h.cache)

	if _, err := runGot(t, env, "clone", first.Packed, cloneDir); err != nil {
		t.Fatalf("got clone from a packed link: %v", err)
	}
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := h.publish()

	out, err := runGot(t, env, "pull", "--repo", cloneDir, "--packed", second.Packed)
	if err != nil {
		t.Fatalf("got pull --packed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("pull from a packed link did not bring the new file: %v", err)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != second.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want %s", head, second.Snapshot.Head.OID)
	}
}

// TestE2EPackedLinkCarriesTheNameAcrossAChat keeps the format honest: a link that
// travelled through a chat client (surrounding whitespace, no padding) must parse to
// the same publication, since that is the only way it is shared.
func TestE2EPackedLinkCarriesTheNameAcrossAChat(t *testing.T) {
	h := newHarness(t)
	result := h.publish()
	// A chat client that wraps a long line and adds a trailing newline is the normal
	// case, not an attack.
	pasted := "  " + result.Packed + "\n"
	parsed, err := packed.Parse(pasted)
	if err != nil {
		t.Fatalf("Parse with surrounding whitespace: %v", err)
	}
	if parsed.Sequence != result.Sequence || parsed.Repository() != result.Repository {
		t.Fatalf("pasted link resolved to %s at %d, want %s at %d",
			parsed.Repository(), parsed.Sequence, result.Repository, result.Sequence)
	}
	out, err := runGot(t, gotOnlyEnv(h.cache), "resolve", "--packed", pasted)
	if err != nil {
		t.Fatalf("got resolve --packed with a pasted link: %v\n%s", err, out)
	}
	if !strings.Contains(out, result.Snapshot.Head.OID) {
		t.Fatalf("resolve printed %q, want the published head %s", out, result.Snapshot.Head.OID)
	}
}

// packedFrom runs `got publish` in a subprocess and returns the share line it
// printed, which is the whole sharing story: whatever the CLI prints is what a user
// pastes, so the test reads that and nothing else.
func (h *harness) packedFrom(t *testing.T, publisher *process) string {
	t.Helper()
	if err := h.waitForLine(publisher, "share gotp2:", 90*time.Second); err != nil {
		t.Fatalf("publish did not print a share line: %v\n%s", err, publisher.output())
	}
	for _, line := range strings.Split(publisher.output(), "\n") {
		if strings.HasPrefix(line, "share gotp2:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "share "))
		}
	}
	t.Fatalf("no share line in publish output:\n%s", publisher.output())
	return ""
}

// TestE2EShareLineIsEnoughToClone is the user-facing contract of sharing: the line
// `got publish` prints is the only thing that has to travel, and a consumer holding
// nothing else can clone, verify and work with the repository.
func TestE2EShareLineIsEnoughToClone(t *testing.T) {
	h := newHarness(t)
	publisher := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer)
	shareLine := h.packedFrom(t, publisher)
	if !strings.HasPrefix(shareLine, "gotp2:") {
		t.Fatalf("share line %q is not a packed link", shareLine)
	}

	cloneDir := filepath.Join(h.root, "shared-clone")
	clone := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "clone", shareLine, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone from the share line: %v\n%s", err, clone.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("the shared line cloned no worktree: %v", err)
	}
	if status := strings.TrimSpace(h.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree is dirty after cloning from a shared line:\n%s", status)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
}
