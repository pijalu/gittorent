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
	"github.com/pijalu/gittorent/internal/source"
)

// TestE2EPullFollowsTheNewestPublicationFromAPackedOrigin is the acceptance test for
// the workflow the README suggests: clone a shared line, keep working, and get updates
// with a plain `got pull`.
//
// A packed link pins one publication, so the clone starts at exactly that publication —
// that is what makes sharing a link reproducible. Its origin is recorded with the
// follow marker, so a later fetch asks for the repository's newest publication and
// falls back to the pin when nobody answers.
func TestE2EPullFollowsTheNewestPublicationFromAPackedOrigin(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")

	// Publish through the CLI so the publication is announced to the private swarm:
	// following by name is what this test is about, and a name nobody published is
	// not findable.
	first := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	firstShare := h.packedFrom(t, first)

	cloneDir := filepath.Join(h.root, "follow-clone")
	if out, err := runGot(t, gotOnlyEnv(h.cache), "clone", firstShare, cloneDir); err != nil {
		t.Fatalf("got clone from a packed link: %v\n%s", err, out)
	}
	origin := strings.TrimSpace(h.mustGit(cloneDir, "config", "--get", "remote.origin.url"))
	if want := "got::follow:" + firstShare; origin != want {
		t.Fatalf("origin is %q, want %q", origin, want)
	}

	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	// The share line is printed before discovery even starts dialing, so it says
	// nothing about the DHT item; waiting for the item itself is what makes the
	// follow lookup below race-free.
	h.packedFrom(t, second)
	waitForItem(t, relay.Addr(), h.pubKey, 2)

	// No locator, no --id, no --peer: the origin carries everything, and discovery
	// finds the newest publication through the same relay the publisher used.
	out, err := runGot(t, h.dhtEnv(relay.Addr()), "pull", "--repo", cloneDir)
	if err != nil {
		t.Fatalf("got pull in a clone made from a packed link: %v\n%s\npublisher:\n%s",
			err, out, second.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("pull did not bring the newest publication's file: %v\n%s", err, out)
	}
	if strings.Contains(out, "pins sequence") {
		t.Fatalf("pull reported a pinned origin it should have followed:\n%s", out)
	}
}

// TestE2EPullFromAPointerOriginFollowsToo proves the pointer form is not a dead end. A
// pointer names its repository inside its own document, so a clone records the follow
// marker in front of the pointer path: the path still answers when discovery is off, and
// a plain `got pull` reaches the newest publication when it is on.
func TestE2EPullFromAPointerOriginFollowsToo(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	h.packedFrom(t, first)

	cloneDir := filepath.Join(h.root, "pointer-follow")
	if out, err := runGot(t, gotOnlyEnv(h.cache), "clone", "--pointer", h.pointer, cloneDir); err != nil {
		t.Fatalf("got clone from a pointer: %v\n%s", err, out)
	}
	origin := strings.TrimSpace(h.mustGit(cloneDir, "config", "--get", "remote.origin.url"))
	if want := "got::" + source.FollowPrefix + h.pointer; origin != want {
		t.Fatalf("origin is %q, want %q: a pointer clone must record that it follows", origin, want)
	}

	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	// The share line is printed before discovery even starts dialing, so it says
	// nothing about the DHT item; waiting for the item itself is what makes the
	// follow lookup below race-free.
	h.packedFrom(t, second)
	waitForItem(t, relay.Addr(), h.pubKey, 2)

	out, err := runGot(t, h.dhtEnv(relay.Addr()), "pull", "--repo", cloneDir)
	if err != nil {
		t.Fatalf("got pull in a clone made from a pointer: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("pull did not follow the newest publication: %v\n%s", err, out)
	}
}

// TestE2EGitPullFollowsTheNewestPublication proves the marker is not a got-only
// convenience: `git pull` in the same clone follows too, because the remote helper and
// the CLI resolve locators through the same mapping.
func TestE2EGitPullFollowsTheNewestPublication(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	firstShare := h.packedFrom(t, first)

	cloneDir := filepath.Join(h.root, "follow-git")
	if out, err := runGot(t, gotOnlyEnv(h.cache), "clone", firstShare, cloneDir); err != nil {
		t.Fatalf("got clone from a packed link: %v\n%s", err, out)
	}
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	// The share line is printed before discovery even starts dialing, so it says
	// nothing about the DHT item; waiting for the item itself is what makes the
	// follow lookup below race-free.
	h.packedFrom(t, second)
	waitForItem(t, relay.Addr(), h.pubKey, 2)

	// git pulls through the helper, which reads the recorded origin.
	if out, err := h.gitWithEnv(h.dhtEnv(relay.Addr()), cloneDir, "pull", "--ff-only"); err != nil {
		t.Fatalf("git pull in a followed clone: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("git pull did not bring the newest publication's file: %v", err)
	}
}

// TestE2EPullFromAPinStillWorksOffline proves the fallback half of the marker: when the
// name cannot be resolved, the pinned publication still answers from the cache, so a
// clone keeps working on a network without discovery instead of failing.
func TestE2EPullFromAPinStillWorksOffline(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := h.publish()

	cloneDir := filepath.Join(h.root, "follow-offline")
	if out, err := runGot(t, gotOnlyEnv(h.cache), "clone", first.Packed, cloneDir); err != nil {
		t.Fatalf("got clone from a packed link: %v\n%s", err, out)
	}
	out, err := runGot(t, gotOnlyEnv(h.cache), "pull", "--repo", cloneDir, "--offline")
	if err != nil {
		t.Fatalf("got pull --offline in a followed clone: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Already up to date.") {
		t.Fatalf("offline pull printed %q, want it to report the pinned publication", out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != first.Snapshot.Head.OID {
		t.Fatalf("offline pull moved HEAD to %s, want %s", head, first.Snapshot.Head.OID)
	}
}

// TestE2EPullFollowIsOptInForAnExplicitPin proves `--follow` covers the other half of
// the user story: a clone that recorded a bare pin (or a link pasted into a pull) can
// follow the newest publication without editing the remote by hand.
func TestE2EPullFollowIsOptInForAnExplicitPin(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := h.publish()

	cloneDir := filepath.Join(h.root, "follow-optin")
	env := gotOnlyEnv(h.cache)
	if out, err := runGot(t, env, "clone", first.Packed, cloneDir); err != nil {
		t.Fatalf("got clone from a packed link: %v\n%s", err, out)
	}
	// A clone whose origin is the bare pin, as an older clone or a manual
	// `got remote add` would leave it.
	h.mustGit(cloneDir, "remote", "set-url", "origin", "got::"+first.Packed)

	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	// The share line is printed before discovery even starts dialing, so it says
	// nothing about the DHT item; waiting for the item itself is what makes the
	// follow lookup below race-free.
	h.packedFrom(t, second)
	waitForItem(t, relay.Addr(), h.pubKey, 2)

	// Without --follow the pinned origin is what gets pulled, and it says so.
	pinned, err := runGot(t, env, "pull", "--repo", cloneDir)
	if err != nil {
		t.Fatalf("got pull from a pinned origin: %v\n%s", err, pinned)
	}
	if !strings.Contains(pinned, "pins sequence 1") || !strings.Contains(pinned, "--follow") {
		t.Fatalf("pinned pull did not offer the remedy:\n%s", pinned)
	}

	out, err := runGot(t, h.dhtEnv(relay.Addr()), "pull", "--repo", cloneDir, "--follow")
	if err != nil {
		t.Fatalf("got pull --follow: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "two.txt")); err != nil {
		t.Fatalf("--follow did not bring the newest publication's file: %v\n%s", err, out)
	}
}
