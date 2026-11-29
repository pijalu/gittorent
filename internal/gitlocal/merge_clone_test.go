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

// TestMergeFastForwardAgreesWithCanonicalGit advances main through go-git and lets
// canonical git confirm the branch, the worktree and the history.
func TestMergeFastForwardAgreesWithCanonicalGit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "feature"}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	featureHead := commitWithFile(t, repo, "feature.txt", "feature\n", "feature commit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}

	if result, err := repo.MergeFastForward("feature"); err != nil {
		t.Fatalf("fast-forward: %v", err)
	} else if result.FastForward != true || result.To != featureHead {
		t.Fatalf("fast-forward result = %+v, want To = %s", result, featureHead)
	}
	if got := gittest.Head(t, dir); got != featureHead {
		t.Fatalf("git HEAD = %s, want the feature commit %s", got, featureHead)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != "main" {
		t.Fatalf("HEAD branch = %q, want main: a fast-forward moves the branch, it does not switch", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "feature.txt")); err != nil {
		t.Fatalf("feature.txt did not arrive in the worktree: %v", err)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")

	// Merging the same ref again is up to date, not an error.
	result, err := repo.MergeFastForward("feature")
	if err != nil {
		t.Fatalf("repeat fast-forward: %v", err)
	}
	if !result.UpToDate {
		t.Fatalf("repeat fast-forward = %+v, want UpToDate: the tip is already contained", result)
	}
}

// TestMergeRefusesNonFastForward is the loud half: a diverged branch must not be
// merged, and the repository must be untouched afterwards.
func TestMergeRefusesNonFastForward(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "feature"}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	commitWithFile(t, repo, "feature.txt", "feature\n", "feature commit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	mainHead := commitWithFile(t, repo, "main.txt", "main\n", "diverging main commit")

	_, err := repo.MergeFastForward("feature")
	if err == nil {
		t.Fatal("merged a diverged branch")
	}
	if !strings.Contains(err.Error(), "not a fast-forward") {
		t.Fatalf("error = %v, want it to say the merge is not a fast-forward", err)
	}
	if got := gittest.Head(t, dir); got != mainHead {
		t.Fatalf("git HEAD = %s, want main untouched at %s", got, mainHead)
	}
	requireCleanInGit(t, dir)
}

// TestMergeRefusesDetachedHead keeps the one case a branch move cannot express.
func TestMergeRefusesDetachedHead(t *testing.T) {
	repo := newGoGitRepo(t)
	head := commitWithFile(t, repo, "base.txt", "base\n", "base")
	if err := repo.Checkout(CheckoutOptions{Commit: head}); err != nil {
		t.Fatalf("detach: %v", err)
	}
	_, err := repo.MergeFastForward("main")
	if err == nil || !strings.Contains(err.Error(), "detached") {
		t.Fatalf("error = %v, want a detached-HEAD refusal", err)
	}
}

// TestMergeFastForwardReportsContainedAfterMerge pins the pull reporting case:
// once a merge commit absorbs a tip, a plain fast-forward of that tip must
// report UpToDate — nothing moved, so reporting a fast-forward would lie about
// where the branch is.
func TestMergeFastForwardReportsContainedAfterMerge(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "feature"}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	commitWithFile(t, repo, "feature.txt", "feature\n", "feature commit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	commitWithFile(t, repo, "main.txt", "main\n", "diverging main commit")

	result, err := repo.Merge("feature")
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if result.FastForward || result.UpToDate {
		t.Fatalf("merge result = %+v, want a merge commit", result)
	}
	// The tip of feature is now contained in the merge commit on main.
	contained, err := repo.MergeFastForward("feature")
	if err != nil {
		t.Fatalf("fast-forward of a contained tip: %v", err)
	}
	if !contained.UpToDate {
		t.Fatalf("contained tip = %+v, want UpToDate", contained)
	}
	if contained.From != contained.To {
		t.Fatalf("contained tip moved %s..%s, want no movement", contained.From, contained.To)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestCloneLocalRepositoryIsTheCanonicalLayout clones through go-git and hands the
// clone to canonical git: same HEAD, same remote config, clean fsck, and a commit
// made there is readable back through go-git.
func TestCloneLocalRepositoryIsTheCanonicalLayout(t *testing.T) {
	source := newGoGitRepo(t)
	sourceDir := source.Path()
	sourceHead := commitWithFile(t, source, "README.md", "# clone\n", "initial commit")
	if err := source.CreateTag("v1", "release\n"); err != nil {
		t.Fatalf("tag: %v", err)
	}

	cloneDir := filepath.Join(t.TempDir(), "clone")
	clone, err := Clone(sourceDir, cloneDir, CloneOptions{})
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if clone.Path() != cloneDir {
		t.Fatalf("clone path = %q, want %q", clone.Path(), cloneDir)
	}
	if got := gittest.Head(t, cloneDir); got != sourceHead {
		t.Fatalf("clone HEAD = %s, want %s", got, sourceHead)
	}
	if got := strings.TrimSpace(gittest.Git(t, cloneDir, "config", "--get", "remote.origin.url")); got != sourceDir {
		t.Fatalf("remote.origin.url = %q, want %q", got, sourceDir)
	}
	if got := strings.TrimSpace(gittest.Git(t, cloneDir, "config", "--get", "remote.origin.fetch")); got != "+refs/heads/*:refs/remotes/origin/*" {
		t.Fatalf("remote.origin.fetch = %q, want git's default refspec", got)
	}
	requireCleanInGit(t, cloneDir)
	gittest.Git(t, cloneDir, "fsck", "--strict", "--no-dangling")
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("clone has no worktree file: %v", err)
	}

	requireCloneCommits(t, clone, cloneDir)
}

// requireCloneCommits proves the clone is mutable through the backend, and that
// canonical git agrees about the result. A clone carries no identity of its own —
// git reads user.name from the global config, which this backend does not consult
// — so the identity is set explicitly.
func requireCloneCommits(t *testing.T, clone *Repo, cloneDir string) {
	t.Helper()
	if err := clone.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("set identity on clone: %v", err)
	}
	clonedHead := commitWithFile(t, clone, "clone.txt", "clone\n", "commit in the clone")
	if got := gittest.Head(t, cloneDir); got != clonedHead {
		t.Fatalf("clone HEAD = %s, want %s", got, clonedHead)
	}
	if author := strings.TrimSpace(gittest.Git(t, cloneDir, "log", "-1", "--pretty=%an <%ae>")); author != "got test <test@example.com>" {
		t.Fatalf("clone author = %q, want the identity we set", author)
	}
	requireCleanInGit(t, cloneDir)
	gittest.Git(t, cloneDir, "fsck", "--strict", "--no-dangling")
}

// TestCloneBareHasNoWorktree pins the bare form: a bare clone is a repository
// canonical git opens as bare, with the same history.
func TestCloneBareHasNoWorktree(t *testing.T) {
	source := newGoGitRepo(t)
	sourceHead := commitWithFile(t, source, "README.md", "# bare\n", "initial commit")
	dir := filepath.Join(t.TempDir(), "bare.git")
	clone, err := Clone(source.Path(), dir, CloneOptions{Bare: true})
	if err != nil {
		t.Fatalf("bare clone: %v", err)
	}
	if !clone.Bare() {
		t.Fatal("bare clone reported a worktree")
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--is-bare-repository")); got != "true" {
		t.Fatalf("git rev-parse --is-bare-repository = %q, want true", got)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD")); got != sourceHead {
		t.Fatalf("bare clone HEAD = %s, want %s", got, sourceHead)
	}
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestCloneBranchChecksOutTheNamedBranch covers the branch selector.
func TestCloneBranchChecksOutTheNamedBranch(t *testing.T) {
	source := newGoGitRepo(t)
	commitWithFile(t, source, "main.txt", "main\n", "main commit")
	if err := source.Checkout(CheckoutOptions{Branch: "feature", Create: true}); err != nil {
		t.Fatalf("checkout -b: %v", err)
	}
	featureHead := commitWithFile(t, source, "feature.txt", "feature\n", "feature commit")

	dir := filepath.Join(t.TempDir(), "clone")
	if _, err := Clone(source.Path(), dir, CloneOptions{Branch: "feature"}); err != nil {
		t.Fatalf("clone branch: %v", err)
	}
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != "feature" {
		t.Fatalf("clone HEAD branch = %q, want feature", got)
	}
	if got := gittest.Head(t, dir); got != featureHead {
		t.Fatalf("clone HEAD = %s, want %s", got, featureHead)
	}
	requireCleanInGit(t, dir)
}

// TestCloneRefusesWhatItCannotServe keeps a network URL from being mistaken for a
// local path: verified snapshots are cloned through got's own path.
func TestCloneRefusesWhatItCannotServe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "target")
	for _, url := range []string{"https://example.invalid/repo.git", "got::got1abc", filepath.Join(t.TempDir(), "missing")} {
		if _, err := Clone(url, dir, CloneOptions{}); err == nil {
			t.Fatalf("clone of %q succeeded", url)
		}
	}
}
