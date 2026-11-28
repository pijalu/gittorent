// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/publish"
)

// TestPublishAndCloneWithoutGitOnPath is the acceptance test for M18: the two
// base features that used to shell out to canonical git — publish (pack
// assembly, verification) and clone (mirror indexing, ref reconciliation,
// integrity check) — run with no `git` anywhere on PATH.
//
// PATH is scrubbed for the whole test, so a single canonical-git call anywhere
// in the pipeline fails the test rather than silently passing. The repository is
// authored through the go-git backend for the same reason, and the resulting
// mirror is then judged by canonical git, invoked through one absolute path the
// test is not allowed to lose — the point is that got no longer needs it, not
// that its output stops being Git.
func TestPublishAndCloneWithoutGitOnPath(t *testing.T) {
	gitBin := requireGitBinary(t)
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	repo := authorWithGoGit(t, sourceDir)
	branchHead, tagHead := authorWithoutGit(t, repo, sourceDir)

	// From here down: no git on PATH for publish or clone.
	t.Setenv("PATH", t.TempDir())
	if found, err := exec.LookPath("git"); err == nil {
		t.Fatalf("git is still reachable at %s; the test would prove nothing", found)
	}

	if _, err := publish.Init(filepath.Join(sourceDir, ".git")); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	pointerPath := filepath.Join(root, "pointer.json")
	result := runPublish(t, sourceDir, pointerPath)
	if result.Sequence != 1 {
		t.Fatalf("publish sequence = %d, want 1", result.Sequence)
	}

	mirror := fetchAuthored(t, root, pointerPath)
	requireMirrorMatchesWithoutGit(t, gitBin, mirror, branchHead, tagHead)
}

// requireGitBinary returns canonical git's absolute path, captured before PATH
// is scrubbed, or skips the test on a machine that has no git to judge with.
func requireGitBinary(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no canonical git available to judge the mirror")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve git path: %v", err)
	}
	return abs
}

// authorWithoutGit writes the same history the canonical-git twin test writes,
// reading the resulting ids back from the backend instead of from `git
// rev-parse`.
func authorWithoutGit(t *testing.T, repo *gitlocal.Repo, dir string) (branch, tag string) {
	t.Helper()
	commitThroughGoGit(t, repo, dir, "README.md", "# go-git authored\n", "initial commit")
	if err := repo.CreateTag("v1", "first release\n"); err != nil {
		t.Fatalf("create tag: %v", err)
	}
	_, tagCommit := headOf(t, repo)
	commitThroughGoGit(t, repo, dir, "second.txt", "second\n", "second commit")
	_, branchCommit := headOf(t, repo)
	return branchCommit, tagCommit
}

// headOf reads HEAD through the backend.
func headOf(t *testing.T, repo *gitlocal.Repo) (ref, commit string) {
	t.Helper()
	ref, commit, err := repo.Head()
	if err != nil {
		t.Fatalf("read HEAD: %v", err)
	}
	return ref, commit
}

// requireMirrorMatchesWithoutGit checks the mirror the same way the canonical
// test does, through git's absolute path: refs must be the authored commits, the
// tag must still be an annotated tag object, and fsck --strict must be clean.
func requireMirrorMatchesWithoutGit(t *testing.T, gitBin string, result *fetch.Result, branchHead, tagHead string) {
	t.Helper()
	if got := strings.TrimSpace(gitAt(t, gitBin, result.MirrorDir, "rev-parse", "refs/heads/main")); got != branchHead {
		t.Fatalf("mirror refs/heads/main = %s, want %s", got, branchHead)
	}
	if got := strings.TrimSpace(gitAt(t, gitBin, result.MirrorDir, "cat-file", "-t", "refs/tags/v1")); got != "tag" {
		t.Fatalf("mirror refs/tags/v1 is a %q, want an annotated tag object", got)
	}
	if got := strings.TrimSpace(gitAt(t, gitBin, result.MirrorDir, "rev-parse", "refs/tags/v1^{commit}")); got != tagHead {
		t.Fatalf("mirror refs/tags/v1 points at %s, want %s", got, tagHead)
	}
	gitAt(t, gitBin, result.MirrorDir, "fsck", "--strict", "--no-dangling", "--no-progress")
}

// gitAt runs one canonical git command by absolute path, with the scrubbed PATH
// still in force.
func gitAt(t *testing.T, gitBin, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s in %s: %v", strings.Join(args, " "), dir, err)
	}
	return string(out)
}
