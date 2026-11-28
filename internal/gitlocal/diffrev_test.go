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
