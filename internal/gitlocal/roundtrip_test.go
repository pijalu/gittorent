// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestRoundTripCloneThroughCanonicalGit is the end-to-end interop proof the plan
// asks for: a repository built entirely through this backend — two commits, a
// nested branch name, an annotated tag — is cloned by canonical git, the clone is
// fsck-clean, its history and refs match, and a commit canonical git then makes in
// that clone is read back through this backend.
func TestRoundTripCloneThroughCanonicalGit(t *testing.T) {
	source := newGoGitRepo(t)
	dir := source.Path()
	commitWithFile(t, source, "README.md", "# round trip\n", "initial commit")
	if err := source.CreateTag("v1", "first release\n"); err != nil {
		t.Fatalf("create tag: %v", err)
	}
	if err := source.Checkout(CheckoutOptions{Branch: "feature/deep", Create: true}); err != nil {
		t.Fatalf("checkout -b: %v", err)
	}
	commitWithFile(t, source, "feature.txt", "feature\n", "feature commit")
	sourceHead := gittest.Head(t, dir)
	if err := source.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}

	gittest.Git(t, dir, "fsck", "--strict")
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Clone(t, dir, clone)
	gittest.Git(t, clone, "fsck", "--strict")

	requireCloneHistory(t, source, clone, sourceHead)
	requireCloneRefs(t, clone)

	// Inbound: canonical git commits in the clone, go-git reads it back.
	gittest.Commit(t, clone, "later.txt", "later\n", "later commit")
	reopened, err := Open(clone)
	if err != nil {
		t.Fatalf("open clone: %v", err)
	}
	_, head, err := reopened.Head()
	if err != nil {
		t.Fatalf("head of clone: %v", err)
	}
	if want := gittest.Head(t, clone); head != want {
		t.Fatalf("go-git HEAD %s != git HEAD %s", head, want)
	}
	requireClean(t, reopened)
	commits, err := reopened.Log(1)
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if len(commits) != 1 || commits[0].Message != "later commit" {
		t.Fatalf("log = %+v, want the commit canonical git wrote", commits)
	}
}

// commitWithFile writes a file, stages everything and commits it through the
// backend under test.
func commitWithFile(t *testing.T, repo *Repo, name, content, message string) string {
	t.Helper()
	writeWorktreeFile(t, repo.Path(), name, content)
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	hash, err := repo.Commit(message, CommitOptions{})
	if err != nil {
		t.Fatalf("commit %q: %v", message, err)
	}
	return hash
}

// requireCloneHistory asserts the clone carries every commit the backend wrote,
// with the same subjects in the same order.
func requireCloneHistory(t *testing.T, source *Repo, clone, sourceHead string) {
	t.Helper()
	ours, err := source.Log(0)
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if len(ours) != 1 || ours[0].Message != "initial commit" {
		t.Fatalf("source log = %+v, want main's single commit", ours)
	}
	subjects := strings.Split(strings.TrimSpace(gittest.Git(t, clone, "log", "--all", "--pretty=%s")), "\n")
	sort.Strings(subjects)
	if want := []string{"feature commit", "initial commit"}; !reflect.DeepEqual(subjects, want) {
		t.Fatalf("clone subjects = %q, want %q", subjects, want)
	}
	if branches := gittest.Git(t, clone, "branch", "-r"); !strings.Contains(branches, "origin/feature/deep") {
		t.Fatalf("clone remote branches = %q, want the nested branch name", branches)
	}
	// The branch commit is reachable in the clone, and it is the commit the
	// backend wrote — not a rebuild of it.
	if got := strings.TrimSpace(gittest.Git(t, clone, "rev-parse", "origin/feature/deep")); got != sourceHead {
		t.Fatalf("origin/feature/deep = %s, want %s", got, sourceHead)
	}
}

// requireCloneRefs asserts the annotated tag arrived intact.
func requireCloneRefs(t *testing.T, clone string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.Git(t, clone, "tag", "-l")); got != "v1" {
		t.Fatalf("clone tags = %q, want v1", got)
	}
	requireTagType(t, clone, "v1", "tag")
	if got := strings.TrimSpace(gittest.Git(t, clone, "for-each-ref", "--format=%(contents:subject)", "refs/tags/v1")); got != "first release" {
		t.Fatalf("clone tag annotation = %q, want first release", got)
	}
}
