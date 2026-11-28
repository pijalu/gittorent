// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

// MergeFastForward moves the current branch to ref when that move only adds
// commits, the way `git merge --ff-only` does. Anything else is refused with the
// reason: merge commits are out of scope (plan.md §6), so a diverged branch is a
// decision for the user, not something this package may invent.
func (r *Repo) MergeFastForward(ref string) error {
	branch, err := r.CurrentBranch()
	if err != nil {
		return err
	}
	if branch == "" {
		return fmt.Errorf("merge %q in %s: HEAD is detached; check out the branch to fast-forward", ref, r.path)
	}
	current, err := r.commit("HEAD")
	if err != nil {
		return err
	}
	target, err := r.commit(ref)
	if err != nil {
		return err
	}
	fastForward, err := current.IsAncestor(target)
	if err != nil {
		return fmt.Errorf("merge %q in %s: compare histories: %w", ref, r.path, err)
	}
	if !fastForward {
		return fmt.Errorf("merge %q in %s: not a fast-forward — %s and %q have diverged, and merge commits are out of scope; rebase %q onto %s instead",
			ref, r.path, branch, ref, ref, branch)
	}
	if current.Hash == target.Hash {
		return nil // already up to date
	}
	return r.moveBranchTo(branch, current.Hash, target.Hash)
}

// moveBranchTo advances branch from old to new and brings the worktree with it,
// rolling the ref back if the worktree cannot follow so the repository is never
// left half-merged.
func (r *Repo) moveBranchTo(branch string, old, next plumbing.Hash) error {
	wt, err := r.worktree()
	if err != nil {
		return err
	}
	name := plumbing.NewBranchReferenceName(branch)
	if err := r.repo.Storer.SetReference(plumbing.NewHashReference(name, next)); err != nil {
		return fmt.Errorf("fast-forward %s in %s: %w", branch, r.path, err)
	}
	// MergeReset keeps local modifications that do not conflict, which is what
	// `git merge --ff-only` does; a conflicting checkout fails and is undone below.
	if err := wt.Reset(&git.ResetOptions{Commit: next, Mode: git.MergeReset}); err != nil {
		if rollback := r.repo.Storer.SetReference(plumbing.NewHashReference(name, old)); rollback != nil {
			return fmt.Errorf("fast-forward %s in %s: %w (and the branch could not be rolled back: %v)", branch, r.path, err, rollback)
		}
		return fmt.Errorf("fast-forward %s in %s: update the worktree: %w", branch, r.path, err)
	}
	return nil
}
