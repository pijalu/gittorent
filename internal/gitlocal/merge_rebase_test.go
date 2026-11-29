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

// divergeFork builds the shape every merge and rebase test needs: a base
// commit, a feature branch with one commit on it, and main diverged with a
// commit of its own. It returns the feature branch's tip.
func divergeFork(t *testing.T, repo *Repo) string {
	t.Helper()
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
	commitWithFile(t, repo, "main.txt", "main\n", "diverging main commit")
	return featureHead
}

// requireCommitAsserts the merge/rebase output through canonical git: subject,
// parents and author of the commit git says HEAD names.
func requireCommit(t *testing.T, dir, wantSubject, wantParents, wantAuthor string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%s")); got != wantSubject {
		t.Fatalf("git subject = %q, want %q", got, wantSubject)
	}
	if wantParents != "" {
		if got := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%P")); got != wantParents {
			t.Fatalf("git parents = %q, want %q", got, wantParents)
		}
	}
	if wantAuthor != "" {
		if got := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%an <%ae>")); got != wantAuthor {
			t.Fatalf("git author = %q, want %q", got, wantAuthor)
		}
	}
}

// TestMergeCreatesACommitCanonicalGitConfirms is the three-way half of merge:
// diverged histories become one merge commit whose parents git reads back in
// merge order, with both sides' files in the worktree.
func TestMergeCreatesACommitCanonicalGitConfirms(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	featureHead := divergeFork(t, repo)
	mainHead := gittest.Head(t, dir)

	result, err := repo.Merge("feature")
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if result.FastForward || result.UpToDate {
		t.Fatalf("merge result = %+v, want a merge commit", result)
	}
	if got := gittest.Head(t, dir); got != result.To {
		t.Fatalf("git HEAD = %s, want the merge commit %s the result reported", got, result.To)
	}
	if result.From != mainHead {
		t.Fatalf("merge From = %s, want the pre-merge head %s", result.From, mainHead)
	}
	// git names the parents first-parent first: our side, then theirs.
	requireCommit(t, dir, "Merge branch 'feature'", mainHead+" "+featureHead, "got test <test@example.com>")
	for _, name := range []string{"base.txt", "main.txt", "feature.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s did not arrive in the worktree: %v", name, err)
		}
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
	gittest.Git(t, dir, "merge-base", "--is-ancestor", "feature", "main")
}

// TestMergeRefusesConflictingChanges pins the file-level rule: a path both
// sides changed differently is refused, and the repository is left exactly as
// it was — branch, worktree file and status.
func TestMergeRefusesConflictingChanges(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "shared.txt", "base\n", "base")
	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "feature"}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	commitWithFile(t, repo, "shared.txt", "feature\n", "feature edit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	mainHead := commitWithFile(t, repo, "shared.txt", "main\n", "main edit")

	_, err := repo.Merge("feature")
	if err == nil {
		t.Fatal("merged conflicting changes to one file")
	}
	if !strings.Contains(err.Error(), "shared.txt") || !strings.Contains(err.Error(), "changed on both sides") {
		t.Fatalf("error = %v, want it to name the conflicting path", err)
	}
	if got := gittest.Head(t, dir); got != mainHead {
		t.Fatalf("git HEAD = %s, want main untouched at %s", got, mainHead)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "shared.txt")); err != nil || string(got) != "main\n" {
		t.Fatalf("shared.txt = %q (%v), want the untouched local side", got, err)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestMergeMergesDisjointChanges proves the happy path is a real three-way:
// each side's own file survives and a file only one side touched arrives from
// that side, without a merge-base entry to lean on for it.
func TestMergeMergesDisjointChanges(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	if err := repo.CreateBranch("feature"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "feature"}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	commitWithFile(t, repo, "feature.txt", "feature\n", "feature adds a file")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	commitWithFile(t, repo, "main.txt", "main\n", "main adds a file")

	result, err := repo.Merge("feature")
	if err != nil {
		t.Fatalf("merge of disjoint changes: %v", err)
	}
	if result.FastForward {
		t.Fatalf("merge result = %+v, want a merge commit", result)
	}
	for name, want := range map[string]string{"base.txt": "base\n", "main.txt": "main\n", "feature.txt": "feature\n"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s after merge: %v", name, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestMergeMessageForms pins the three phrasings a merge message can take, so
// `git log` output stays familiar: branch refs, remote-tracking refs, raw ids.
func TestMergeMessageForms(t *testing.T) {
	t.Run("branch", func(t *testing.T) {
		repo := newGoGitRepo(t)
		divergeFork(t, repo)
		if _, err := repo.Merge("feature"); err != nil {
			t.Fatalf("merge: %v", err)
		}
		requireCommit(t, repo.Path(), "Merge branch 'feature'", "", "")
	})
	t.Run("remote-tracking", func(t *testing.T) {
		repo := newGoGitRepo(t)
		featureHead := divergeFork(t, repo)
		if err := repo.RecordOriginTip("feature", featureHead); err != nil {
			t.Fatalf("record origin tip: %v", err)
		}
		if _, err := repo.Merge("refs/remotes/origin/feature"); err != nil {
			t.Fatalf("merge: %v", err)
		}
		requireCommit(t, repo.Path(), "Merge remote-tracking branch 'origin/feature'", "", "")
	})
	t.Run("raw commit id", func(t *testing.T) {
		repo := newGoGitRepo(t)
		featureHead := divergeFork(t, repo)
		if _, err := repo.Merge(featureHead); err != nil {
			t.Fatalf("merge: %v", err)
		}
		requireCommit(t, repo.Path(), "Merge commit '"+featureHead[:7]+"'", "", "")
	})
}

// divergeForkNamed is divergeFork with the fork's own commits on main and the
// upstream side behind a remote-tracking ref, the shape a refused `got pull`
// leaves: the fork commits on main, the snapshot tip is origin/main.
func divergeForkNamed(t *testing.T, repo *Repo) (upstreamTip string) {
	t.Helper()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	base := gittest.Head(t, repo.Path())
	upstreamTip = base
	if err := repo.RecordOriginTip("main", base); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	// The upstream side advances; the fork is not on it, so advance a branch
	// we keep as the upstream's tip and record it.
	if err := repo.CreateBranch("upstream-side"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "upstream-side"}); err != nil {
		t.Fatalf("checkout upstream-side: %v", err)
	}
	upstreamTip = commitWithFile(t, repo, "up.txt", "upstream\n", "upstream commit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if err := repo.RecordOriginTip("main", upstreamTip); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	commitWithFile(t, repo, "fork1.txt", "fork one\n", "fork commit one")
	commitWithFile(t, repo, "fork2.txt", "fork two\n", "fork commit two")
	return upstreamTip
}

// TestRebaseReplaysOntoUpstream is the fork workflow's rebase: the fork's own
// commits are re-created on top of the upstream tip, author and message kept,
// committer replaced, and canonical git confirms the linear result.
func TestRebaseReplaysOntoUpstream(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	divergeForkNamed(t, repo)
	forkHead := gittest.Head(t, dir)

	result, err := repo.Rebase("refs/remotes/origin/main")
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if result.UpToDate || result.Replayed != 2 || result.Skipped != 0 {
		t.Fatalf("rebase result = %+v, want 2 replayed commits", result)
	}
	if result.From != forkHead {
		t.Fatalf("rebase From = %s, want the pre-rebase head %s", result.From, forkHead)
	}
	if got := gittest.Head(t, dir); got != result.To {
		t.Fatalf("git HEAD = %s, want the rebased tip %s", got, result.To)
	}
	requireLinearHistory(t, dir,
		[]string{"fork commit two", "fork commit one", "upstream commit", "base"},
		"got test <test@example.com>")
	for _, name := range []string{"base.txt", "up.txt", "fork1.txt", "fork2.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s did not arrive in the worktree: %v", name, err)
		}
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
	gittest.Git(t, dir, "merge-base", "--is-ancestor", "refs/remotes/origin/main", "main")
}

// requireLinearHistory asserts the rebase's output shape through canonical git:
// subjects newest-first in exactly the given order, no merge commits anywhere,
// and the given author kept on every commit.
func requireLinearHistory(t *testing.T, dir string, wantSubjects []string, wantAuthor string) {
	t.Helper()
	subjects := strings.Split(strings.TrimSpace(gittest.Git(t, dir, "log", "--pretty=%s")), "\n")
	if strings.Join(subjects, "|") != strings.Join(wantSubjects, "|") {
		t.Fatalf("git log subjects = %q, want %q", subjects, wantSubjects)
	}
	if got := gittest.Git(t, dir, "log", "--merges", "--oneline"); strings.TrimSpace(got) != "" {
		t.Fatalf("history still has merge commits: %q", got)
	}
	authors := strings.Split(strings.TrimSpace(gittest.Git(t, dir, "log", "--pretty=%an <%ae>")), "\n")
	for _, author := range authors {
		if author != wantAuthor {
			t.Fatalf("git log authors = %q, want every commit authored by %q", authors, wantAuthor)
		}
	}
}

// TestRebaseSkipsAnAlreadyAppliedCommit covers the drop: a fork commit whose
// change upstream already carries is skipped, the way git rebase drops an
// applied patch, and the branch lands on the upstream tip.
func TestRebaseSkipsAnAlreadyAppliedCommit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	base := gittest.Head(t, dir)
	if err := repo.RecordOriginTip("main", base); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	if err := repo.CreateBranch("upstream-side"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "upstream-side"}); err != nil {
		t.Fatalf("checkout upstream-side: %v", err)
	}
	upstreamTip := commitWithFile(t, repo, "shared.txt", "same content\n", "upstream writes it")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if err := repo.RecordOriginTip("main", upstreamTip); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	// The fork's commit makes the same change, as a different commit: a
	// patch-id match is what git rebase drops, and an equal tree is what got
	// drops — same content, no new information to replay.
	commitWithFile(t, repo, "shared.txt", "same content\n", "fork writes the same")

	result, err := repo.Rebase("refs/remotes/origin/main")
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if result.Replayed != 0 || result.Skipped != 1 {
		t.Fatalf("rebase result = %+v, want the commit skipped", result)
	}
	if got := gittest.Head(t, dir); got != upstreamTip {
		t.Fatalf("git HEAD = %s, want the upstream tip %s", got, upstreamTip)
	}
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestRebaseRefusesConflictingChanges keeps the stop safe: a fork commit that
// cannot be replayed cleanly stops the rebase with the path named, and the
// branch, the worktree and the status are exactly where they were.
func TestRebaseRefusesConflictingChanges(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "shared.txt", "base\n", "base")
	base := gittest.Head(t, dir)
	if err := repo.RecordOriginTip("main", base); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	if err := repo.CreateBranch("upstream-side"); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "upstream-side"}); err != nil {
		t.Fatalf("checkout upstream-side: %v", err)
	}
	upstreamTip := commitWithFile(t, repo, "shared.txt", "upstream\n", "upstream edit")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if err := repo.RecordOriginTip("main", upstreamTip); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	forkHead := commitWithFile(t, repo, "shared.txt", "fork\n", "fork edit")

	_, err := repo.Rebase("refs/remotes/origin/main")
	if err == nil {
		t.Fatal("rebased a conflicting commit")
	}
	if !strings.Contains(err.Error(), "shared.txt") {
		t.Fatalf("error = %v, want it to name the conflicting path", err)
	}
	if got := gittest.Head(t, dir); got != forkHead {
		t.Fatalf("git HEAD = %s, want the fork head untouched at %s", got, forkHead)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "shared.txt")); err != nil || string(got) != "fork\n" {
		t.Fatalf("shared.txt = %q (%v), want the fork's version still on disk", got, err)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestRebaseUpToDateWhenContained covers the quiet case: upstream is already
// contained in the branch, so nothing replays and nothing moves.
func TestRebaseUpToDateWhenContained(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	commitWithFile(t, repo, "base.txt", "base\n", "base")
	base := gittest.Head(t, dir)
	if err := repo.RecordOriginTip("main", base); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	forkHead := commitWithFile(t, repo, "fork.txt", "fork\n", "fork commit")

	result, err := repo.Rebase("refs/remotes/origin/main")
	if err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if !result.UpToDate || result.Replayed != 0 {
		t.Fatalf("rebase result = %+v, want up to date", result)
	}
	if got := gittest.Head(t, dir); got != forkHead {
		t.Fatalf("git HEAD = %s, want it unmoved at %s", got, forkHead)
	}
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}

// TestRebaseLinearisesAMergeCommit covers the fork that already merged once:
// the merge commit in the replayed range is not re-created, its surviving
// sides replay as the linear chain a fork tracking an upstream wants.
func TestRebaseLinearisesAMergeCommit(t *testing.T) {
	repo := newGoGitRepo(t)
	dir := repo.Path()
	divergeForkNamed(t, repo)
	// The fork merges the snapshot in, then upstream moves again.
	if _, err := repo.Merge("refs/remotes/origin/main"); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := repo.Checkout(CheckoutOptions{Branch: "upstream-side"}); err != nil {
		t.Fatalf("checkout upstream-side: %v", err)
	}
	newUpstream := commitWithFile(t, repo, "up2.txt", "upstream two\n", "upstream commit two")
	if err := repo.Checkout(CheckoutOptions{Branch: "main"}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if err := repo.RecordOriginTip("main", newUpstream); err != nil {
		t.Fatalf("record origin tip: %v", err)
	}
	merged := gittest.Head(t, dir)
	commitWithFile(t, repo, "fork3.txt", "fork three\n", "fork commit three")

	result, err := repo.Rebase("refs/remotes/origin/main")
	if err != nil {
		t.Fatalf("rebase after a merge: %v", err)
	}
	// fork commit one, fork commit two (out of the merge), fork commit three.
	if result.Replayed != 3 || result.Skipped != 0 {
		t.Fatalf("rebase result = %+v, want the three non-merge commits replayed", result)
	}
	requireLinearHistory(t, dir,
		[]string{"fork commit three", "fork commit two", "fork commit one", "upstream commit two", "upstream commit", "base"},
		"got test <test@example.com>")
	if got := gittest.Head(t, dir); got != result.To || got == merged {
		t.Fatalf("git HEAD = %s, want a rewritten linear tip", got)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict", "--no-dangling")
}
