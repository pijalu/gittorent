// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestInitHonoursDefaultBranchAndBareness covers the two init knobs the porcelain
// needs: the branch HEAD points at before the first commit, and a repository with
// no worktree. Both are checked with canonical git, not with go-git reading back
// what go-git wrote.
func TestInitHonoursDefaultBranchAndBareness(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := Init(dir, InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if name, err := repo.CurrentBranch(); err != nil || name != "main" {
		t.Fatalf("CurrentBranch = (%q, %v), want main", name, err)
	}
	if want := strings.TrimSpace(gittest.Git(t, dir, "symbolic-ref", "--short", "HEAD")); want != "main" {
		t.Fatalf("git sees HEAD on %q, want main", want)
	}
	if repo.Bare() {
		t.Fatal("worktree repository reported as bare")
	}

	bare := filepath.Join(t.TempDir(), "bare.git")
	bareRepo, err := Init(bare, InitOptions{Bare: true, DefaultBranch: "trunk"})
	if err != nil {
		t.Fatalf("init bare: %v", err)
	}
	if !bareRepo.Bare() {
		t.Fatal("bare repository reported as a worktree")
	}
	if got := strings.TrimSpace(gittest.Git(t, bare, "rev-parse", "--is-bare-repository")); got != "true" {
		t.Fatalf("git rev-parse --is-bare-repository = %q, want true", got)
	}
	if got := strings.TrimSpace(gittest.Git(t, bare, "symbolic-ref", "--short", "HEAD")); got != "trunk" {
		t.Fatalf("bare HEAD = %q, want trunk", got)
	}
	gittest.Git(t, bare, "fsck", "--strict")
}

// TestInitRefusesInvalidDefaultBranch keeps a bad branch name from becoming a
// repository canonical git cannot open.
func TestInitRefusesInvalidDefaultBranch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	if _, err := Init(dir, InitOptions{DefaultBranch: "bad..name"}); err == nil {
		t.Fatal("init accepted an invalid default branch name")
	}
}

// TestAddAndCommitAgreeWithCanonicalGit is the outbound interop test for the
// write path: a commit go-git produced is the commit canonical git reads, with
// the same ID, subject, index and a clean fsck.
func TestAddAndCommitAgreeWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "a.txt", "one\n")

	requireStatus(t, repo, "a.txt")
	if err := repo.Add("a.txt"); err != nil {
		t.Fatalf("add: %v", err)
	}
	requireStatus(t, repo, "a.txt")

	commit, err := repo.Commit("initial commit", CommitOptions{})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	requireClean(t, repo)

	if head := gittest.Head(t, dir); head != commit {
		t.Fatalf("git HEAD = %s, go-git commit = %s", head, commit)
	}
	if subject := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%s")); subject != "initial commit" {
		t.Fatalf("git log subject = %q", subject)
	}
	if files := strings.TrimSpace(gittest.Git(t, dir, "ls-files")); files != "a.txt" {
		t.Fatalf("git ls-files = %q, want a.txt", files)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict")
}

// TestAddStagesDeletionAndEverything covers the two other shapes of `git add`:
// staging a removal, and staging the whole worktree with no arguments.
func TestAddStagesDeletionAndEverything(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "keep.txt", "keep\n")
	writeWorktreeFile(t, dir, "drop.txt", "drop\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add all: %v", err)
	}
	if _, err := repo.Commit("first", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "drop.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	writeWorktreeFile(t, dir, "keep.txt", "kept\n")
	if err := repo.Add("drop.txt"); err != nil {
		t.Fatalf("stage deletion: %v", err)
	}
	requireStatuses(t, repo, "D  drop.txt", " M keep.txt")

	if _, err := repo.Commit("drop one file", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if files := strings.TrimSpace(gittest.Git(t, dir, "ls-files")); files != "keep.txt" {
		t.Fatalf("git ls-files = %q, want keep.txt only", files)
	}
	// The deletion is committed; the edit that was never added is still pending,
	// which is the difference `git add <path>` makes.
	requireStatuses(t, repo, " M keep.txt")
	if err := repo.Add(); err != nil {
		t.Fatalf("add all: %v", err)
	}
	if _, err := repo.Commit("keep the edit", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict")
}

// TestCommitRefusesWhatGitRefuses keeps the two loud failures of `git commit`:
// no message, and no identity to attribute the commit to.
func TestCommitRefusesWhatGitRefuses(t *testing.T) {
	repo := newBareIdentityRepo(t)
	writeWorktreeFile(t, repo.Path(), "a.txt", "one\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("   ", CommitOptions{}); err == nil {
		t.Fatal("commit accepted an empty message")
	}
	if _, err := repo.Commit("no identity", CommitOptions{}); err == nil {
		t.Fatal("commit invented an identity: want a loud failure")
	}
	// A configured identity is enough, and the explicit override wins over it.
	if err := repo.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("set identity: %v", err)
	}
	if _, err := repo.Commit("configured", CommitOptions{}); err != nil {
		t.Fatalf("commit with configured identity: %v", err)
	}
	override := &Signature{Name: "Override", Email: "override@example.com"}
	if _, err := repo.Commit("override", CommitOptions{All: true, AllowEmpty: true, Author: override}); err != nil {
		t.Fatalf("commit with override: %v", err)
	}
	if author := strings.TrimSpace(gittest.Git(t, repo.Path(), "log", "-1", "--pretty=%an <%ae>")); author != "Override <override@example.com>" {
		t.Fatalf("git sees author %q, want the override", author)
	}
}

// TestStatusHonoursGitignore is the ignored-files half of staging: a file matched
// by .gitignore is neither reported as untracked nor swept in by `got add`, which
// is exactly what canonical git does with the same worktree.
func TestStatusHonoursGitignore(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, ".gitignore", "*.log\nbuild/\n")
	writeWorktreeFile(t, dir, "keep.txt", "keep\n")
	writeWorktreeFile(t, dir, "noise.log", "noise\n")
	writeWorktreeFile(t, dir, "build/artifact.o", "object\n")

	requireStatuses(t, repo, "?? .gitignore", "?? keep.txt")
	if want := gitStatusPorcelain(t, dir); !reflect.DeepEqual(statusEntries(t, repo), want) {
		t.Fatalf("go-git status = %q, git status --porcelain = %q", statusEntries(t, repo), want)
	}

	if err := repo.Add(); err != nil {
		t.Fatalf("add all: %v", err)
	}
	if _, err := repo.Commit("honour gitignore", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if files := strings.TrimSpace(gittest.Git(t, dir, "ls-files")); files != ".gitignore\nkeep.txt" {
		t.Fatalf("git ls-files = %q, want only the unignored files", files)
	}
	requireCleanInGit(t, dir)
}

// statusEntries returns the Status entries, failing on error.
func statusEntries(t *testing.T, repo *Repo) []string {
	t.Helper()
	changes, err := repo.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	return changes
}

// TestStatusAgreesWithGitStatusPorcelain compares the two notations directly:
// every code our Status reports is the code `git status --porcelain` reports, in
// a worktree carrying one file per state at once.
func TestStatusAgreesWithGitStatusPorcelain(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "staged.txt", "one\n")
	writeWorktreeFile(t, dir, "modified.txt", "one\n")
	writeWorktreeFile(t, dir, "deleted.txt", "one\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("base", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}

	writeWorktreeFile(t, dir, "staged.txt", "two\n")
	writeWorktreeFile(t, dir, "staged-and-modified.txt", "one\n")
	if err := repo.Add("staged.txt"); err != nil {
		t.Fatalf("add staged: %v", err)
	}
	writeWorktreeFile(t, dir, "modified.txt", "changed\n")
	if err := os.Remove(filepath.Join(dir, "deleted.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	writeWorktreeFile(t, dir, "untracked.txt", "new\n")

	ours, err := repo.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	// Compare as sets: git prints tracked changes and untracked files in its own
	// section order, while Status returns one path-sorted list. What has to agree
	// is the code and the path of every entry, not git's presentation order.
	sort.Strings(ours)
	if want := gitStatusPorcelain(t, dir); !reflect.DeepEqual(ours, want) {
		t.Fatalf("go-git status = %q\ngit status --porcelain = %q", ours, want)
	}
}

// TestBranchesAgreeWithCanonicalGit covers branch creation, listing and deletion
// in both directions: what go-git creates git sees, what git creates go-git sees.
func TestBranchesAgreeWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "a.txt", "one\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("base", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}

	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "refs/heads/feature")); got != gittest.Head(t, dir) {
		t.Fatalf("git refs/heads/feature = %s, want HEAD", got)
	}
	if err := repo.CreateBranch("feature"); err == nil {
		t.Fatal("create branch overwrote an existing branch")
	}

	gittest.Git(t, dir, "branch", "canonical")
	requireBranchNames(t, repo, "canonical", "feature", "main")

	requireCurrentOnly(t, repo, "main")
	if err := repo.DeleteBranch("main"); err == nil {
		t.Fatal("deleted the current branch")
	}
	if err := repo.DeleteBranch("feature"); err != nil {
		t.Fatalf("delete branch: %v", err)
	}
	if err := repo.DeleteBranch("feature"); err == nil {
		t.Fatal("deleted a branch that does not exist")
	}
	requireBranchNames(t, repo, "canonical", "main")
	gittest.Git(t, dir, "fsck", "--strict")

	branches, err := repo.Branches()
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	if len(branches) != 2 || !branches[1].Current {
		t.Fatalf("branches = %+v, want main current", branches)
	}
}

// TestCheckoutAgreesWithCanonicalGit switches branches through go-git and lets
// canonical git say whether the worktree and HEAD moved with it.
func TestCheckoutAgreesWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")

	if err := repo.Checkout(CheckoutOptions{Branch: "topic", Create: true}); err != nil {
		t.Fatalf("checkout -b: %v", err)
	}
	requireCurrentBranchInGit(t, dir, "topic")
	topicHead := commitWithFile(t, repo, "topic.txt", "topic\n", "topic commit")

	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "topic.txt")); !os.IsNotExist(err) {
		t.Fatal("topic.txt survived the switch back to main")
	}
	requireCleanInGit(t, dir)
	requireInboundCheckout(t, repo, dir, topicHead)
	requireCheckoutRefusals(t, repo, topicHead)
	gittest.Git(t, dir, "fsck", "--strict")
}

// requireInboundCheckout lets canonical git switch branches and asserts go-git
// reports the branch and the history git left behind.
func requireInboundCheckout(t *testing.T, repo *Repo, dir, topicHead string) {
	t.Helper()
	gittest.Git(t, dir, "checkout", "-q", "topic")
	if name, err := repo.CurrentBranch(); err != nil || name != "topic" {
		t.Fatalf("CurrentBranch = (%q, %v), want topic", name, err)
	}
	if _, head, err := repo.Head(); err != nil || head != topicHead {
		t.Fatalf("HEAD = (%v, %s), want topic HEAD %s", err, head, topicHead)
	}
}

// requireCheckoutRefusals keeps the two ambiguous checkouts loud: no target at
// all, and a branch and a commit at once.
func requireCheckoutRefusals(t *testing.T, repo *Repo, hash string) {
	t.Helper()
	if err := repo.Checkout(CheckoutOptions{}); err == nil {
		t.Fatal("checkout with no target succeeded")
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "topic", Commit: hash}); err == nil {
		t.Fatal("checkout accepted a branch and a commit at once")
	}
}

func requireCurrentBranchInGit(t *testing.T, dir, want string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != want {
		t.Fatalf("git HEAD branch = %q, want %q", got, want)
	}
}

// TestTagsAgreeWithCanonicalGit covers annotated and lightweight tags in both
// directions, including what `git cat-file -t` says each one is.
func TestTagsAgreeWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "a.txt", "one\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("base", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}

	if err := repo.CreateTag("v1", "release one\n"); err != nil {
		t.Fatalf("create annotated tag: %v", err)
	}
	if err := repo.CreateTag("light", ""); err != nil {
		t.Fatalf("create lightweight tag: %v", err)
	}
	requireTagType(t, dir, "v1", "tag")
	requireTagType(t, dir, "light", "commit")

	gittest.Git(t, dir, "tag", "-a", "v2", "-m", "release two")
	tags, err := repo.Tags()
	if err != nil {
		t.Fatalf("tags: %v", err)
	}
	requireTags(t, tags)
	v2 := requireTag(t, tags, "v2")
	if !v2.Annotated || v2.Message != "release two" {
		t.Fatalf("v2 = %+v, want the annotated tag canonical git wrote", v2)
	}
	if v1 := requireTag(t, tags, "v1"); v1.Commit != gittest.Head(t, dir) {
		t.Fatalf("v1 resolves to %s, want HEAD %s", v1.Commit, gittest.Head(t, dir))
	}
	if err := repo.DeleteTag("light"); err != nil {
		t.Fatalf("delete tag: %v", err)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "tag", "-l")); got != "v1\nv2" {
		t.Fatalf("git tag -l = %q, want v1 and v2", got)
	}
	gittest.Git(t, dir, "fsck", "--strict")
}

// TestRemotesAgreeWithCanonicalGit checks that a remote go-git adds is a remote
// git can fetch from, refspec included, and reads one git added.
func TestRemotesAgreeWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	if err := repo.AddRemote("origin", "https://example.invalid/repo.git"); err != nil {
		t.Fatalf("add remote: %v", err)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "config", "--get", "remote.origin.url")); got != "https://example.invalid/repo.git" {
		t.Fatalf("git remote.origin.url = %q", got)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "config", "--get", "remote.origin.fetch")); got != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("git remote.origin.fetch = %q, want git's default refspec", got)
	}
	if err := repo.AddRemote("origin", "https://example.invalid/other.git"); err == nil {
		t.Fatal("add remote replaced an existing remote")
	}

	gittest.Git(t, dir, "remote", "add", "upstream", "../upstream.git")
	remotes, err := repo.Remotes()
	if err != nil {
		t.Fatalf("remotes: %v", err)
	}
	if len(remotes) != 2 || remotes[0].Name != "origin" || remotes[1].Name != "upstream" {
		t.Fatalf("remotes = %+v, want origin and upstream", remotes)
	}
	if err := repo.RemoveRemote("origin"); err != nil {
		t.Fatalf("remove remote: %v", err)
	}
	if out, err := gittest.GitOutput(dir, "config", "--get", "remote.origin.url"); err == nil {
		t.Fatalf("git still has remote.origin.url = %q", strings.TrimSpace(out))
	}
	if err := repo.RemoveRemote("origin"); err == nil {
		t.Fatal("removed a remote that does not exist")
	}
}

// TestDiffIsApplicableByCanonicalGit is the interop test for diff: the patch
// go-git renders must reproduce the target tree when canonical `git apply` applies
// it. The tree hash is the assertion — a tree is content-addressed, so equality
// means every byte of the change round-tripped.
func TestDiffIsApplicableByCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "keep.txt", "one\ntwo\nthree\n")
	writeWorktreeFile(t, dir, "gone.txt", "bye\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("base", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := repo.CreateTag("v1", ""); err != nil {
		t.Fatalf("tag: %v", err)
	}
	writeWorktreeFile(t, dir, "keep.txt", "one\ntwo point five\nthree\n")
	writeWorktreeFile(t, dir, "added.txt", "new\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("change things", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	wantTree := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^{tree}"))

	for _, tc := range []struct{ from, to, base string }{
		{"", "HEAD", "HEAD~1"},
		{"HEAD~1", "HEAD", "HEAD~1"},
		{"v1", "HEAD", "v1"},
	} {
		patch, err := repo.Diff(tc.from, tc.to)
		if err != nil {
			t.Fatalf("diff %q..%q: %v", tc.from, tc.to, err)
		}
		if !strings.Contains(patch, "diff --git a/keep.txt b/keep.txt") {
			t.Fatalf("diff %q..%q has no keep.txt header:\n%s", tc.from, tc.to, patch)
		}
		requirePatchReproducesTree(t, repo.Path(), tc.base, patch, wantTree)
	}
}

// TestDiffOfRootCommitIsTheWholeTree covers the no-parent case: the diff of a
// root commit must apply to an empty repository and reproduce its tree.
func TestDiffOfRootCommitIsTheWholeTree(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	writeWorktreeFile(t, dir, "a.txt", "alpha\n")
	writeWorktreeFile(t, dir, "nested/b.txt", "beta\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("root", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	wantTree := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^{tree}"))
	patch, err := repo.Diff("", "HEAD")
	if err != nil {
		t.Fatalf("diff root: %v", err)
	}
	requirePatchReproducesTree(t, dir, "", patch, wantTree)
}

// TestDiffRefusesUnknownRevision keeps a typo from producing an empty diff.
func TestDiffRefusesUnknownRevision(t *testing.T) {
	repo := newGoGitRepo(t)
	if _, err := repo.Diff("no-such-branch", "HEAD"); err == nil {
		t.Fatal("diff accepted an unknown revision")
	}
}
