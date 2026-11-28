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
)

// The engines must cross the swarm, not just the ops layer. These tests run
// the shipped binaries in subprocesses whose PATH decides which engine
// verifies what, over real loopback torrents: the git-less side exercises
// the built-in engine end to end, and canonical git judges the result.

// TestE2EPublishesWithoutGitAndClonesWithGit is the git-less publisher half
// of the cross-engine guarantee. With no git on PATH the publisher runs on
// the built-in engine alone — it reads a canonical-git repository, packs,
// verifies and seeds it — and the publication it produces still clones
// cleanly through canonical git and its remote helper.
func TestE2EPublishesWithoutGitAndClonesWithGit(t *testing.T) {
	h := newHarness(t)
	nested := strings.Repeat("nested bytes\n", 30)
	gittest.Commit(t, h.repoDir, "docs/deep/nested.txt", nested, "second commit")
	head := gittest.Head(t, h.repoDir)

	// PATH holds exactly the built binaries: no git anywhere on the
	// publisher's side.
	publisherEnv := envWith(os.Environ(),
		"PATH="+binaries,
		"GOT_CACHE="+h.cache,
		"GOT_DHT=off",
	)
	publisher := startProcess(t, publisherEnv, filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer)
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("publish without git on PATH: %v\n%s", err, publisher.output())
	}

	lsRemote := h.mustGit(h.root, "ls-remote", h.remote())
	if !strings.Contains(lsRemote, "refs/heads/main") {
		t.Fatalf("ls-remote output %q does not list refs/heads/main", lsRemote)
	}
	cloneDir := filepath.Join(h.root, "clone")
	if out, err := h.git(h.root, "clone", h.remote(), cloneDir); err != nil {
		t.Fatalf("git clone of a git-less publication: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); got != head {
		t.Fatalf("clone HEAD = %s, want %s", got, head)
	}
	data, err := os.ReadFile(filepath.Join(cloneDir, "docs", "deep", "nested.txt"))
	if err != nil || string(data) != nested {
		t.Fatalf("the clone did not check out nested.txt correctly (read err %v)", err)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	publisher.kill()
}

// TestE2EClonesWithoutGit is the git-less client half. The publication is
// produced in-process by the canonical engine, and `got clone` — run with no
// git reachable — must verify, download and check it out with the built-in
// engine alone. Canonical git only judges the finished clone afterwards.
func TestE2EClonesWithoutGit(t *testing.T) {
	h := newHarness(t)
	nested := strings.Repeat("nested bytes\n", 30)
	gittest.Commit(t, h.repoDir, "docs/deep/nested.txt", nested, "second commit")
	head := gittest.Head(t, h.repoDir)
	h.publish()

	clientEnv := envWith(os.Environ(),
		"PATH="+binaries,
		"GOT_CACHE="+filepath.Join(h.root, "client-cache"),
		"GOT_DHT=off",
	)
	cloneDir := filepath.Join(h.root, "nogit-clone")
	clone := startProcess(t, clientEnv, filepath.Join(binaries, "got"),
		"clone", "--pointer", h.pointer, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone without git on PATH: %v\n%s", err, clone.output())
	}

	// The worktree arrived without any git having run on the client side.
	data, err := os.ReadFile(filepath.Join(cloneDir, "docs", "deep", "nested.txt"))
	if err != nil || string(data) != nested {
		t.Fatalf("the git-less clone did not check out nested.txt correctly (read err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("the git-less clone is missing README.md: %v", err)
	}
	// Canonical git then judges the repository a git-less client built.
	if got := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); got != head {
		t.Fatalf("git-less clone HEAD = %s, want %s", got, head)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
}
