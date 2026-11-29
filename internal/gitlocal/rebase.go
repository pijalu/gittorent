// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// RebaseResult says what a Rebase did.
type RebaseResult struct {
	// Branch is the branch that was rebased.
	Branch string
	// Upstream is the ref the branch was replayed onto.
	Upstream string
	// From and To are the commit ids before and after.
	From string
	To   string
	// Replayed counts commits re-created on top of upstream.
	Replayed int
	// Skipped counts commits whose change was already contained upstream, the
	// way git rebase drops an already-applied patch.
	Skipped int
	// UpToDate reports that the branch already contained upstream.
	UpToDate bool
}

// Rebase replays the commits of the current branch that upstream does not
// contain onto upstream, rewriting the branch to the replayed chain. Author
// and message of every replayed commit are preserved; the committer is the
// current identity, as git rebase does.
//
// Merge commits in the replayed range are not re-created: their non-base
// sides are already individual commits, and replaying those linearises the
// branch, which is what a fork tracking an upstream wants. A commit whose
// change upstream already has is skipped. A conflicting commit stops the
// rebase with the path named and nothing on disk changed: the branch and
// worktree stay exactly where they were, because the replay happens in memory
// and only the final branch move touches the worktree.
func (r *Repo) Rebase(upstream string) (RebaseResult, error) {
	branch, head, up, done, result, err := r.rebasePrelude(upstream)
	if err != nil || done {
		return result, err
	}
	if err := r.requireCleanWorktree("rebase", upstream); err != nil {
		return RebaseResult{}, err
	}
	base, err := r.mergeBaseOf(head, up, upstream)
	if err != nil {
		return RebaseResult{}, err
	}
	chain, err := r.linearisedChain(head, base, upstream)
	if err != nil {
		return RebaseResult{}, err
	}
	newTip, replayed, skipped, err := r.replayChain(chain, up.Hash)
	if err != nil {
		return RebaseResult{}, err
	}
	return r.finishRebase(branch, upstream, head, newTip, replayed, skipped)
}

// rebasePrelude resolves the branch, the head and the upstream, and reports
// done with the result when there is nothing to replay: the upstream is
// already contained in the branch, so a rebase would move nothing.
func (r *Repo) rebasePrelude(upstream string) (branch string, head, up *object.Commit, done bool, done_result RebaseResult, err error) {
	branch, err = r.CurrentBranch()
	if err != nil {
		return "", nil, nil, false, RebaseResult{}, err
	}
	if branch == "" {
		return "", nil, nil, false, RebaseResult{}, fmt.Errorf("rebase %q in %s: HEAD is detached; check out the branch to rebase", upstream, r.path)
	}
	head, err = r.commit("HEAD")
	if err != nil {
		return "", nil, nil, false, RebaseResult{}, err
	}
	up, err = r.commit(upstream)
	if err != nil {
		return "", nil, nil, false, RebaseResult{}, err
	}
	contained, err := up.IsAncestor(head)
	if err != nil {
		return "", nil, nil, false, RebaseResult{}, fmt.Errorf("rebase %q in %s: compare histories: %w", upstream, r.path, err)
	}
	if contained {
		return branch, head, up, true, RebaseResult{Branch: branch, Upstream: upstream, From: head.Hash.String(), To: head.Hash.String(), UpToDate: true}, nil
	}
	return branch, head, up, false, RebaseResult{}, nil
}

// finishRebase moves the branch to the replayed tip when the replay changed
// anything, and reports what happened.
func (r *Repo) finishRebase(branch, upstream string, head *object.Commit, newTip plumbing.Hash, replayed, skipped int) (RebaseResult, error) {
	if newTip != head.Hash {
		if err := r.moveBranchTo(branch, head.Hash, newTip); err != nil {
			return RebaseResult{}, err
		}
	}
	return RebaseResult{
		Branch:   branch,
		Upstream: upstream,
		From:     head.Hash.String(),
		To:       newTip.String(),
		Replayed: replayed,
		Skipped:  skipped,
	}, nil
}

// replayChain re-creates the chain's commits on top of tip, in order, skipping
// the ones whose change upstream already carries. It returns the new tip and
// the replay/skip counts.
func (r *Repo) replayChain(chain []*object.Commit, tip plumbing.Hash) (plumbing.Hash, int, int, error) {
	newTip := tip
	replayed, skipped := 0, 0
	for _, commit := range chain {
		next, skip, err := r.replayCommit(commit, newTip)
		if err != nil {
			return plumbing.ZeroHash, 0, 0, err
		}
		if skip {
			skipped++
			continue
		}
		newTip = next
		replayed++
	}
	return newTip, replayed, skipped, nil
}

// shortHash is the 7-character form every refusal names a commit with.
func shortHash(hash plumbing.Hash) string {
	s := hash.String()
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// messageSubject is a commit message's first line.
func messageSubject(message string) string {
	for i := 0; i < len(message); i++ {
		if message[i] == '\n' {
			return strings.TrimRight(message[:i], "\r")
		}
	}
	return message
}

// mergeBaseOf resolves the merge base with the error text a rebase needs.
func (r *Repo) mergeBaseOf(head, up *object.Commit, upstream string) (*object.Commit, error) {
	bases, err := head.MergeBase(up)
	if err != nil {
		return nil, fmt.Errorf("rebase %q in %s: find the merge base: %w", upstream, r.path, err)
	}
	if len(bases) == 0 {
		return nil, fmt.Errorf("rebase %q in %s: the histories share no common ancestor and unrelated histories are not rebased", upstream, r.path)
	}
	return bases[0], nil
}

// linearisedChain returns the commits reachable from head that base does not
// contain, parents before children, merge commits left out: replaying their
// surviving sides linearises the branch, which is what a fork tracking an
// upstream wants from a rebase.
func (r *Repo) linearisedChain(head, base *object.Commit, upstream string) ([]*object.Commit, error) {
	baseSet, err := r.ancestorsOf(base)
	if err != nil {
		return nil, err
	}
	return r.chainFrom(head, baseSet, upstream)
}

// chainFrom walks head's history, skipping everything base already contains,
// and collects the surviving commits parents-first. Merge commits are left
// out: their surviving sides are in the chain individually, and replaying
// those is what linearises the branch.
func (r *Repo) chainFrom(head *object.Commit, baseSet map[plumbing.Hash]bool, upstream string) ([]*object.Commit, error) {
	var chain []*object.Commit
	visited := make(map[plumbing.Hash]bool)
	var visit func(*object.Commit) error
	visit = func(commit *object.Commit) error {
		if visited[commit.Hash] {
			return nil
		}
		visited[commit.Hash] = true
		if baseSet[commit.Hash] {
			return nil // base's side: replaying stops here
		}
		for _, parent := range commit.ParentHashes {
			parentCommit, err := object.GetCommit(r.repo.Storer, parent)
			if err != nil {
				return fmt.Errorf("rebase %q in %s: read parent %s: %w", upstream, r.path, shortHash(parent), err)
			}
			if err := visit(parentCommit); err != nil {
				return err
			}
		}
		if len(commit.ParentHashes) <= 1 {
			chain = append(chain, commit)
		}
		return nil
	}
	if err := visit(head); err != nil {
		return nil, err
	}
	return chain, nil
}

// ancestorsOf lists every commit reachable from commit.
func (r *Repo) ancestorsOf(commit *object.Commit) (map[plumbing.Hash]bool, error) {
	set := make(map[plumbing.Hash]bool)
	var walk func(*object.Commit) error
	walk = func(c *object.Commit) error {
		if set[c.Hash] {
			return nil
		}
		set[c.Hash] = true
		for _, parent := range c.ParentHashes {
			parentCommit, err := object.GetCommit(r.repo.Storer, parent)
			if err != nil {
				return fmt.Errorf("read parent %s in %s: %w", shortHash(parent), r.path, err)
			}
			if err := walk(parentCommit); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(commit); err != nil {
		return nil, fmt.Errorf("walk the history of %s in %s: %w", shortHash(commit.Hash), r.path, err)
	}
	return set, nil
}

// replayCommit applies one commit on top of tip as a three-way merge whose
// base is the commit's own parent. skip reports that the result would add
// nothing — the change is already contained in tip.
func (r *Repo) replayCommit(commit *object.Commit, tip plumbing.Hash) (plumbing.Hash, bool, error) {
	base, ours, theirs, err := r.treesForReplay(commit, tip)
	if err != nil {
		return plumbing.ZeroHash, false, err
	}
	merged, conflicts := threeWay(base, ours, theirs)
	if len(conflicts) > 0 {
		return plumbing.ZeroHash, false, conflictError("rebase", messageSubject(commit.Message), r.path, conflicts)
	}
	tree, err := r.writeTree(merged)
	if err != nil {
		return plumbing.ZeroHash, false, err
	}
	tipTree, err := r.commitTree(tip)
	if err != nil {
		return plumbing.ZeroHash, false, err
	}
	if tree == tipTree {
		return plumbing.ZeroHash, true, nil // the change is already upstream
	}
	rebased, err := r.writeCommit(tree, []plumbing.Hash{tip}, &commit.Author, r.committerNow(), commit.Message)
	if err != nil {
		return plumbing.ZeroHash, false, err
	}
	return rebased, false, nil
}

// treesForReplay reads the three trees one replay step needs: the commit's
// parent tree as the base, the current tip as ours, the commit as theirs.
func (r *Repo) treesForReplay(commit *object.Commit, tip plumbing.Hash) (base, ours, theirs map[string]mergeEntry, err error) {
	if len(commit.ParentHashes) == 0 {
		return nil, nil, nil, fmt.Errorf("rebase %s in %s: the commit has no parent to merge against", shortHash(commit.Hash), r.path)
	}
	parentCommit, err := object.GetCommit(r.repo.Storer, commit.ParentHashes[0])
	if err != nil {
		return nil, nil, nil, fmt.Errorf("rebase %s in %s: read the parent: %w", shortHash(commit.Hash), r.path, err)
	}
	parentTree, err := parentCommit.Tree()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("rebase %s in %s: read the parent tree: %w", shortHash(commit.Hash), r.path, err)
	}
	if base, err = r.flattenTree(parentTree.Hash); err != nil {
		return nil, nil, nil, err
	}
	tipTree, err := r.commitTree(tip)
	if err != nil {
		return nil, nil, nil, err
	}
	if ours, err = r.flattenTree(tipTree); err != nil {
		return nil, nil, nil, err
	}
	commitTree, err := commit.Tree()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("rebase %s in %s: read the commit tree: %w", shortHash(commit.Hash), r.path, err)
	}
	if theirs, err = r.flattenTree(commitTree.Hash); err != nil {
		return nil, nil, nil, err
	}
	return base, ours, theirs, nil
}

// commitTree resolves a commit hash to its tree hash.
func (r *Repo) commitTree(hash plumbing.Hash) (plumbing.Hash, error) {
	commit, err := object.GetCommit(r.repo.Storer, hash)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("read commit %s in %s: %w", shortHash(hash), r.path, err)
	}
	return commit.TreeHash, nil
}

// committerNow is the identity commits written by merge and rebase carry: the
// repository's resolved signature, stamped now.
func (r *Repo) committerNow() *object.Signature {
	sig, err := r.signature(nil, time.Now())
	if err != nil {
		// requireCleanWorktree and the callers already resolved the identity;
		// an error here is a programming error, not a user condition.
		return &object.Signature{Name: "got", Email: "got@invalid", When: time.Now().Truncate(time.Second)}
	}
	return sig
}
