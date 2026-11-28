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

// TestDiffWorktreeIsTheUnstagedChange is the interop test for `git diff`: the
// patch go-git renders, applied by canonical git to a clean clone at HEAD, must
// reproduce the worktree — edited file, deleted file, and no untracked file.
func TestDiffWorktreeIsTheUnstagedChange(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "a.txt", "one\n", "base")
	commitWithFile(t, repo, "b.txt", "two\n", "add b")

	writeWorktreeFile(t, dir, "a.txt", "one\nmore\n")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	writeWorktreeFile(t, dir, "untracked.txt", "not in the diff\n")

	patch, err := repo.DiffWorktree()
	if err != nil {
		t.Fatalf("diff worktree: %v", err)
	}
	requirePatchMentions(t, patch, "diff --git a/a.txt b/a.txt", "+more", "diff --git a/b.txt b/b.txt", "-two")
	if strings.Contains(patch, "untracked.txt") {
		t.Fatalf("worktree diff includes an untracked file:\n%s", patch)
	}
	requireWorktreePatchReproducesStatus(t, dir, patch)
}

// TestDiffStagedIsTheIndexAgainstHead is the interop test for `git diff --cached`:
// a staged edit appears, an unstaged one does not.
func TestDiffStagedIsTheIndexAgainstHead(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "staged.txt", "one\n", "base")
	commitWithFile(t, repo, "unstaged.txt", "one\n", "add unstaged")

	writeWorktreeFile(t, dir, "staged.txt", "one\nstaged line\n")
	if err := repo.Add("staged.txt"); err != nil {
		t.Fatalf("add: %v", err)
	}
	writeWorktreeFile(t, dir, "unstaged.txt", "one\nworktree line\n")

	patch, err := repo.DiffStaged()
	if err != nil {
		t.Fatalf("diff staged: %v", err)
	}
	requirePatchMentions(t, patch, "+staged line")
	if strings.Contains(patch, "worktree line") {
		t.Fatalf("staged diff includes an unstaged edit:\n%s", patch)
	}
	// The staged patch must be applicable by canonical git to a clean clone.
	requirePatchReproducesIndex(t, dir, patch)
}

// TestDiffStagedSeesAFirstCommit covers the unborn-HEAD case: everything staged
// in a repository with no history diffs against nothing.
func TestDiffStagedSeesAFirstCommit(t *testing.T) {
	repo := newGoGitRepo(t)
	writeWorktreeFile(t, repo.Path(), "first.txt", "hello\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	patch, err := repo.DiffStaged()
	if err != nil {
		t.Fatalf("diff staged on unborn HEAD: %v", err)
	}
	requirePatchMentions(t, patch, "diff --git a/first.txt b/first.txt", "+hello")
}

// TestShowPrintsTheCommitAndItsPatch pins `git show`'s essentials against what
// canonical git reports for the same commit.
func TestShowPrintsTheCommitAndItsPatch(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "a.txt", "one\n", "base")
	commitWithFile(t, repo, "a.txt", "one\ntwo\n", "second commit")

	out, err := repo.Show("HEAD")
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	head := gittest.Head(t, dir)
	author := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%an <%ae>"))
	requirePatchMentions(t, out, "commit "+head, "Author: "+author, "    second commit", "+two")
}

// TestCommitAmendReplacesTheCommitNeck keeps `commit --amend` honest: one commit
// fewer than two plain commits, the same parent, a new ID, and a clean fsck.
func TestCommitAmendReplacesTheCommitNeck(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	first := commitWithFile(t, repo, "a.txt", "one\n", "base")
	second := commitWithFile(t, repo, "b.txt", "two\n", "second")

	writeWorktreeFile(t, dir, "c.txt", "three\n")
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	amended, err := repo.Commit("second, amended", CommitOptions{Amend: true})
	if err != nil {
		t.Fatalf("amend: %v", err)
	}
	if amended == second {
		t.Fatal("amend reused the commit ID it replaced")
	}
	if got := gittest.Head(t, dir); got != amended {
		t.Fatalf("git HEAD = %s, want the amended commit %s", got, amended)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^")); got != first {
		t.Fatalf("amended commit parent = %s, want %s", got, first)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-list", "--count", "HEAD")); got != "2" {
		t.Fatalf("commit count = %s, want 2 (amend replaces, never adds)", got)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%s")); got != "second, amended" {
		t.Fatalf("subject = %q", got)
	}
	if files := strings.TrimSpace(gittest.Git(t, dir, "ls-files")); files != "a.txt\nb.txt\nc.txt" {
		t.Fatalf("git ls-files = %q, want the amended tree", files)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// requirePatchMentions asserts every fragment appears in the patch.
func requirePatchMentions(t *testing.T, patch string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(patch, fragment) {
			t.Fatalf("patch is missing %q:\n%s", fragment, patch)
		}
	}
}

// requireWorktreePatchReproducesStatus applies patch to a clean clone at HEAD and
// asserts canonical git then reports the same worktree our Status reports.
func requireWorktreePatchReproducesStatus(t *testing.T, sourceDir, patch string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "worktree-apply")
	gittest.Clone(t, sourceDir, dir)
	gittest.Git(t, dir, "checkout", "-q", "--", ".")
	applyPatchMode(t, dir, patch, false)

	source := sortedStatus(t, sourceDir)
	applied := sortedStatus(t, dir)
	// The application directory is a clone, so its status is about files only:
	// an applied deletion and an applied edit show up the same way they do at the
	// source, minus the untracked file the patch never carried.
	if want := filterStatus(source, "untracked.txt"); !reflect.DeepEqual(applied, want) {
		t.Fatalf("applied patch status = %q, want %q (source %q)", applied, want, source)
	}
}

// requirePatchReproducesIndex applies an index-vs-HEAD patch with --index, which
// is what makes the result staged, and asserts git agrees it is staged.
func requirePatchReproducesIndex(t *testing.T, sourceDir, patch string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "index-apply")
	gittest.Clone(t, sourceDir, dir)
	applyPatchMode(t, dir, patch, true)
	staged := strings.TrimSpace(gittest.Git(t, dir, "diff", "--cached", "--name-only"))
	if staged == "" {
		t.Fatalf("git sees nothing staged after applying the patch:\n%s", patch)
	}
}

// applyPatchMode feeds patch to canonical `git apply`, optionally into the index.
func applyPatchMode(t *testing.T, dir, patch string, staged bool) {
	t.Helper()
	args := []string{"apply"}
	if staged {
		args = append(args, "--index")
	}
	args = append(args, "-")
	cmd := gittest.Command(t, dir, args...)
	cmd.Stdin = strings.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s\npatch:\n%s", err, out, patch)
	}
}

// sortedStatus returns `git status --porcelain` as sorted lines.
func sortedStatus(t *testing.T, dir string) []string {
	t.Helper()
	return gitStatusPorcelain(t, dir)
}

// filterStatus drops the status lines whose path is in drop.
func filterStatus(lines []string, drop ...string) []string {
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		skipped := false
		for _, path := range drop {
			if strings.HasSuffix(line, " "+path) {
				skipped = true
			}
		}
		if !skipped {
			kept = append(kept, line)
		}
	}
	sort.Strings(kept)
	return kept
}
