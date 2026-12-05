// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/got/internal/gittest"
)

// TestE2EPullUpdatesACloneWithoutGit is the acceptance test for the update half of
// the lifecycle: a clone made by `got`, a new publication, and `got pull` moving the
// working copy — with nothing but got's own binaries on PATH.
//
// The point is the missing `git`: cloning into an existing directory is refused by
// canonical git as well, so without this verb a got-only user could read a clone but
// never update it.
func TestE2EPullUpdatesACloneWithoutGit(t *testing.T) {
	h := newHarness(t)
	first := h.publish()
	cloneDir := filepath.Join(h.root, "clone")
	env := gotOnlyEnv(h.cache)

	if _, err := runGot(t, env, "clone", "--pointer", h.pointer, cloneDir); err != nil {
		t.Fatalf("got clone without git: %v", err)
	}
	gittest.Commit(t, h.repoDir, "second.txt", "second\n", "second commit")
	second := h.publish()
	if second.Sequence <= first.Sequence {
		t.Fatalf("second publication is sequence %d, want more than %d", second.Sequence, first.Sequence)
	}

	out, err := runGot(t, env, "pull", "--repo", cloneDir)
	if err != nil {
		t.Fatalf("got pull without git: %v\n%s", err, out)
	}
	if !strings.Contains(out, "fast-forward") {
		t.Fatalf("got pull printed %q, want the fast-forward it performed", out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "second.txt")); err != nil {
		t.Fatalf("pull did not bring the new file into the worktree: %v", err)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != second.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want the published head %s", head, second.Snapshot.Head.OID)
	}
	if status := strings.TrimSpace(h.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("worktree is dirty after pull:\n%s", status)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")

	// A second pull has nothing to do and says so instead of rewriting refs.
	again, err := runGot(t, env, "pull", "--repo", cloneDir)
	if err != nil {
		t.Fatalf("second got pull: %v\n%s", err, again)
	}
	if !strings.Contains(again, "Already up to date") {
		t.Fatalf("second pull printed %q, want it to report being up to date", again)
	}
}

// gotOnlyEnv is a PATH holding got's own binaries and nothing else, which is how the
// test proves no base operation needs canonical git.
func gotOnlyEnv(cache string) []string {
	return []string{
		"PATH=" + binaries,
		"HOME=" + os.Getenv("HOME"),
		"GOT_CACHE=" + cache,
		// Direct and discovery-free, for the same reasons the harness gitEnv
		// is: a default-policy pull here would start a daemon whose state dir
		// falls back to a relative path in this process's working directory.
		"GOT_NO_DAEMON=1",
		"GOT_DHT=off",
		"GOT_NO_TRACKER=1",
		"LC_ALL=C",
	}
}

// runGot runs the got binary with env and returns its combined output.
func runGot(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	return runGotDir(t, env, "", args...)
}

func runGotDir(t *testing.T, env []string, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(binaries, "got"), args...)
	cmd.Dir = dir
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}
