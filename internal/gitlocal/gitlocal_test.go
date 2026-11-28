// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestGoGitRepositoryIsReadableByCanonicalGit is the outbound half of the
// interop requirement: a repository created and written by go-git must be a
// repository canonical git reads without repair.
func TestGoGitRepositoryIsReadableByCanonicalGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := Init(dir, InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if got := repo.Path(); got != dir {
		t.Fatalf("path = %q, want %q", got, dir)
	}
	requireUnbornHead(t, repo)

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# go-git\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	requireStatus(t, repo, "README.md")

	// Canonical git must agree about the repository it did not create.
	gittest.Git(t, dir, "add", "README.md")
	gittest.Git(t, dir, "commit", "-q", "-m", "initial commit")
	requireClean(t, repo)
	requireHeadAgrees(t, repo, dir)
	gittest.Git(t, dir, "fsck", "--strict")
}

// TestCanonicalGitRepositoryIsReadableByGoGit is the inbound half: a repository
// canonical git wrote — the shape a verified mirror takes — must be readable
// through the go-git backend without conversion.
func TestCanonicalGitRepositoryIsReadableByGoGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	first := gittest.InitWorktree(t, dir, "main")
	if first == "" {
		t.Fatal("canonical git produced no initial commit")
	}
	gittest.Commit(t, dir, "second.txt", "second\n", "second commit")

	repo, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ref, head, err := repo.Head()
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	if ref != "refs/heads/main" || head == first {
		t.Fatalf("HEAD = (%q, %q), want refs/heads/main and the second commit", ref, head)
	}
	requireClean(t, repo)

	commits := requireLog(t, repo, 0, 2)
	if commits[0].Message != "second commit" || commits[1].Message != "initial commit" {
		t.Fatalf("log order = [%q %q], want newest first", commits[0].Message, commits[1].Message)
	}
	if commits[0].Hash != head {
		t.Fatalf("log head %s != HEAD %s", commits[0].Hash, head)
	}
	requireLog(t, repo, 1, 1)
}

// TestBareRepositoryHasNoStatus documents the one operation a bare repository
// cannot answer: it has no worktree, so there is nothing to report and no error
// to raise.
func TestBareRepositoryHasNoStatus(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bare.git")
	repo, err := Init(dir, InitOptions{Bare: true})
	if err != nil {
		t.Fatalf("init bare: %v", err)
	}
	changes, err := repo.Status()
	if err != nil {
		t.Fatalf("status of bare repository: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("bare status = %q, want no entries", changes)
	}
	if _, err := Open(dir); err != nil {
		t.Fatalf("reopen bare: %v", err)
	}
}

func requireUnbornHead(t *testing.T, repo *Repo) {
	t.Helper()
	if ref, commit, err := repo.Head(); err != nil || ref != "" || commit != "" {
		t.Fatalf("unborn HEAD = (%q, %q, %v), want empty", ref, commit, err)
	}
}

// requireStatus asserts the worktree reports exactly one change touching file.
func requireStatus(t *testing.T, repo *Repo, file string) {
	t.Helper()
	changes, err := repo.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(changes) != 1 || !strings.HasSuffix(changes[0], file) {
		t.Fatalf("status = %q, want one entry for %s", changes, file)
	}
}

// requireClean asserts go-git sees no pending change in the worktree.
func requireClean(t *testing.T, repo *Repo) {
	t.Helper()
	changes, err := repo.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("status = %q, want a clean worktree", changes)
	}
}

// requireHeadAgrees asserts go-git and canonical git resolve the same HEAD.
func requireHeadAgrees(t *testing.T, repo *Repo, dir string) {
	t.Helper()
	ref, commit, err := repo.Head()
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	if want := gittest.Head(t, dir); commit != want {
		t.Fatalf("go-git HEAD %s != git rev-parse %s", commit, want)
	}
	if !strings.HasPrefix(ref, "refs/heads/") {
		t.Fatalf("HEAD ref = %q, want a branch ref", ref)
	}
}

// requireLog asserts Log returns exactly want commits.
func requireLog(t *testing.T, repo *Repo, limit, want int) []Commit {
	t.Helper()
	commits, err := repo.Log(limit)
	if err != nil {
		t.Fatalf("log(%d): %v", limit, err)
	}
	if len(commits) != want {
		t.Fatalf("log(%d) returned %d commits, want %d: %+v", limit, len(commits), want, commits)
	}
	return commits
}
