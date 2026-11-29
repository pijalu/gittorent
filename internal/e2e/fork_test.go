// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
)

// forkFixture is one fork's private world: the fork's working copy (a clone of
// the harness repository with its own repository key), the pointer its own
// publications write, and the client directory a reader clones into.
type forkFixture struct {
	h          *harness
	forkDir    string
	pointer    string
	torrent    string
	clientDir  string
	lastResult *publish.Result
}

// newFork clones the harness repository and gives the clone its own identity
// and signing key, the way a fork maintainer works: the clone tracks the
// upstream pointer, the fork publishes under its own repository id.
func newFork(t *testing.T, h *harness, name string) *forkFixture {
	t.Helper()
	f := &forkFixture{
		h:         h,
		forkDir:   filepath.Join(h.root, name+"-fork"),
		pointer:   filepath.Join(h.root, name+"-pointer.json"),
		torrent:   filepath.Join(h.root, name+"-publication.torrent"),
		clientDir: filepath.Join(h.root, name+"-client"),
	}
	env := gotOnlyEnv(h.cache)
	if out, err := runGot(t, env, "clone", "--pointer", h.pointer, f.forkDir); err != nil {
		t.Fatalf("got clone for the fork: %v\n%s", err, out)
	}
	if out, err := runGot(t, env, "init", "--repo", f.forkDir,
		"--user", "Fork Maintainer <fork@example.com>"); err != nil {
		t.Fatalf("got init for the fork: %v\n%s", err, out)
	}
	// gittest.Commit drives real git, and a clone carries no identity of its
	// own — the same gap `got init --user` covers for got's own commits.
	h.mustGit(f.forkDir, "config", "user.name", "Fork Maintainer")
	h.mustGit(f.forkDir, "config", "user.email", "fork@example.com")
	return f
}

// commit adds one file and commits it with the given author, through the git
// the fork maintainer would use — the got vocabulary drives everything else.
func (f *forkFixture) commit(t *testing.T, file, content, message string) string {
	t.Helper()
	return gittest.Commit(f.h.t, f.forkDir, file, content, message)
}

// publish publishes the fork's current state under its own repository id.
func (f *forkFixture) publish(t *testing.T) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    f.forkDir,
		PointerPath: f.pointer,
		TorrentPath: f.torrent,
		Now:         func() time.Time { return time.Date(2026, 11, 27, 13, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("fork publish: %v", err)
	}
	f.lastResult = result
	t.Cleanup(result.Seeder.Close)
	return result
}

// forkID is the fork's repository id, which must differ from the upstream's:
// the fork signs with its own key.
func (f *forkFixture) forkID(t *testing.T) string {
	t.Helper()
	return f.lastResult.Snapshot.Repository
}

// TestE2EForkMergesUpstreamAndKeepsClientsFastForwarding is the fork workflow
// the pull --merge verb exists for: the fork commits its own work, the
// upstream publishes, the fork merges the snapshot into its diverged branch,
// and every client of the fork keeps fast-forwarding — the merge commit is
// what preserves the ancestry a plain pull needs.
func TestE2EForkMergesUpstreamAndKeepsClientsFastForwarding(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	first := h.publish()

	f := newFork(t, h, "merge")
	env := gotOnlyEnv(h.cache)
	forkTip := f.commit(t, "fork.txt", "fork\n", "fork commit")

	// The upstream moves; the fork's branch has diverged from the snapshot.
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	second := h.publish()
	requirePullRefusal(t, env, f.forkDir)

	// pull --merge makes the decision: a merge commit on the fork's branch.
	out, err := runGot(t, env, "pull", "--merge", "--repo", f.forkDir)
	if err != nil {
		t.Fatalf("got pull --merge: %v\n%s", err, out)
	}
	if !strings.Contains(out, "merged as") {
		t.Fatalf("pull --merge printed %q, want the merge it performed", out)
	}
	mergeHead := requireMergeCommit(t, h, f.forkDir, forkTip, second.Snapshot.Head.OID)

	// The fork publishes its own sequence 1, whose head is the merge commit:
	// the fork's own id, no rewrite warning, ancestry intact.
	pub := f.publish(t)
	if pub.Snapshot.Head.OID != mergeHead {
		t.Fatalf("fork published head = %s, want the merge commit %s", pub.Snapshot.Head.OID, mergeHead)
	}
	if len(pub.RewrittenRefs) != 0 {
		t.Fatalf("fork's first publication rewrote %q, want none", pub.RewrittenRefs)
	}
	if f.forkID(t) == first.Snapshot.Repository {
		t.Fatal("the fork published under the upstream's repository id")
	}

	// A client of the fork clones it and later pulls again: the merge must
	// not have broken fast-forwarding for anyone downstream.
	f.commit(t, "fork2.txt", "fork two\n", "fork commit two")
	cloneForkClient(t, env, f)
	gittest.Commit(t, f.forkDir, "fork3.txt", "fork three\n", "fork commit three")
	again := f.publish(t)
	if len(again.RewrittenRefs) != 0 {
		t.Fatalf("fork's second publication rewrote %q, want a fast-forward", again.RewrittenRefs)
	}
	requireClientFastForward(t, env, f, again.Snapshot.Head.OID)
}

// requirePullRefusal pins the diverged-branch refusal a plain pull gives, with
// both remedies named — the decision point `got pull --merge` and `got rebase`
// exist for.
func requirePullRefusal(t *testing.T, env []string, repoDir string) {
	t.Helper()
	out, err := runGot(t, env, "pull", "--repo", repoDir)
	if err == nil {
		t.Fatalf("plain pull into a diverged fork succeeded:\n%s", out)
	}
	for _, want := range []string{"diverged", "--merge", "got rebase"} {
		if !strings.Contains(out, want) {
			t.Fatalf("pull refusal = %q, want it to say %q", out, want)
		}
	}
}

// requireMergeCommit checks the merge a pull --merge left behind: a new
// two-parent commit in merge order, strict-clean, with the snapshot contained.
// It returns the merge commit's id.
func requireMergeCommit(t *testing.T, h *harness, forkDir, forkTip, snapshotTip string) string {
	t.Helper()
	mergeHead := gittest.Head(t, forkDir)
	if mergeHead == forkTip || mergeHead == snapshotTip {
		t.Fatalf("HEAD after pull --merge = %s, want a new merge commit", mergeHead)
	}
	parents := strings.Fields(h.mustGit(forkDir, "log", "-1", "--pretty=%P"))
	if len(parents) != 2 || parents[0] != forkTip || parents[1] != snapshotTip {
		t.Fatalf("merge parents = %q, want %s then %s", parents, forkTip, snapshotTip)
	}
	h.mustGit(forkDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	h.mustGit(forkDir, "merge-base", "--is-ancestor", "refs/remotes/origin/main", "main")
	return mergeHead
}

// cloneForkClient clones the fork's current publication into the fixture's
// client directory, the way a reader of the fork would.
func cloneForkClient(t *testing.T, env []string, f *forkFixture) {
	t.Helper()
	if out, err := runGot(t, env, "clone", "--pointer", f.pointer, f.clientDir); err != nil {
		t.Fatalf("client clone of the fork: %v\n%s", err, out)
	}
}

// requireClientFastForward proves a client of the fork still fast-forwards:
// the merge preserved the ancestry every later plain pull leans on.
func requireClientFastForward(t *testing.T, env []string, f *forkFixture, wantHead string) {
	t.Helper()
	out, err := runGot(t, env, "pull", "--repo", f.clientDir)
	if err != nil {
		t.Fatalf("client pull from the fork: %v\n%s", err, out)
	}
	if !strings.Contains(out, "fast-forward") {
		t.Fatalf("client pull printed %q, want the fast-forward the merge preserved", out)
	}
	if head := gittest.Head(t, f.clientDir); head != wantHead {
		t.Fatalf("client HEAD = %s, want the fork's newest head %s", head, wantHead)
	}
}

// TestE2EForkRebasesAndPublishingWarns is the rebase half: replaying the
// fork's commits rewrites its public ref, so the next publication carries the
// warning data and a client that cloned the pre-rebase publication is
// stranded — refused with the remedies, exactly like a diverged pull.
func TestE2EForkRebasesAndPublishingWarns(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	h.publish()

	f := newFork(t, h, "rebase")
	env := gotOnlyEnv(h.cache)
	// The fork's first publication is what its first client clones.
	f.commit(t, "fork.txt", "fork\n", "fork commit")
	f.publish(t)
	cloneForkClient(t, env, f)
	preRebase := gittest.Head(t, f.forkDir)

	// Upstream moves; the fork refuses to pull, then rebases onto the tip.
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	h.publish()
	requirePullRefusal(t, env, f.forkDir)
	rebased := requireRebase(t, env, h, f, preRebase)

	// The rewritten branch is exactly what the publish-side warning is for.
	pub := f.publish(t)
	if pub.Snapshot.Head.OID != rebased {
		t.Fatalf("fork published head = %s, want the rebased tip %s", pub.Snapshot.Head.OID, rebased)
	}
	requireRewrote(t, pub.RewrittenRefs, "refs/heads/main")

	// The client that cloned before the rebase is stranded: ancestry is gone,
	// and the refusal has to say what to do instead of failing silently.
	out, err := runGot(t, env, "pull", "--repo", f.clientDir)
	if err == nil {
		t.Fatalf("stranded client pull succeeded:\n%s", out)
	}
	if !strings.Contains(out, "diverged") || !strings.Contains(out, "--merge") {
		t.Fatalf("stranded client refusal = %q, want the divergence and the remedies", out)
	}
	if head := gittest.Head(t, f.clientDir); head != preRebase {
		t.Fatalf("stranded client HEAD = %s, want it unmoved at %s", head, preRebase)
	}
}

// requireRebase runs `got rebase` in the fork and checks the replay: one
// commit re-created on top of the snapshot tip, the original author kept, and
// a strict-clean repository. It returns the rebased tip.
func requireRebase(t *testing.T, env []string, h *harness, f *forkFixture, preRebase string) string {
	t.Helper()
	out, err := runGot(t, env, "rebase", "--repo", f.forkDir)
	if err != nil {
		t.Fatalf("got rebase: %v\n%s", err, out)
	}
	if !strings.Contains(out, "rebased 1 commit(s)") {
		t.Fatalf("got rebase printed %q, want the replay it performed", out)
	}
	rebased := gittest.Head(t, f.forkDir)
	if rebased == preRebase {
		t.Fatal("rebase left the branch where it was")
	}
	if author := strings.TrimSpace(h.mustGit(f.forkDir, "log", "-1", "--pretty=%an <%ae>")); author != "got test <test@example.com>" {
		t.Fatalf("rebased author = %q, want the original author preserved", author)
	}
	h.mustGit(f.forkDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	return rebased
}

// requireRewrote asserts the publication's rewrite list names the ref a rebase
// moved — the data the publish-side warning is printed from.
func requireRewrote(t *testing.T, rewritten []string, want string) {
	t.Helper()
	for _, ref := range rewritten {
		if ref == want {
			return
		}
	}
	t.Fatalf("rewritten refs = %q, want %q named", rewritten, want)
}
