// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitlocal"
)

// This file is the last step of a lifecycle that starts with `got clone`: bringing
// an existing working copy up to a snapshot that has already been fetched and
// verified. It is deliberately separate from the verification path — nothing here
// decides what is trustworthy, it only moves bytes that passed every check into the
// repository the user works in.
//
// The alternative, re-running `got clone`, cannot do this: cloning into an existing
// directory fails, which is the behaviour canonical git has too. So an update needs
// its own verb, and it has to work with no `git` binary, because a clone made by got
// must stay usable without one.

// applyResult describes what an update did to a working copy.
type applyResult struct {
	// Ref is the branch that moved, e.g. "refs/heads/main".
	Ref string
	// From and To are the commit ids before and after; equal when nothing moved.
	From string
	To   string
	// UpToDate reports that the working copy already had this snapshot.
	UpToDate bool
}

// applyMirror brings the working copy at worktreeDir up to the verified mirror at
// mirrorDir, fast-forwarding the checked-out branch.
//
// The objects travel as one pack built from the mirror and installed into the
// working repository — the same primitives the mirror itself is assembled with —
// and the branch moves with the built-in engine, which refuses a divergent history
// instead of inventing a merge commit.
func applyMirror(ctx context.Context, mirrorDir, worktreeDir string) (applyResult, error) {
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return applyResult{}, err
	}
	repo, err := gitlocal.Open(worktreeDir)
	if err != nil {
		return applyResult{}, err
	}
	branch, err := repo.CurrentBranch()
	if err != nil {
		return applyResult{}, err
	}
	if branch == "" {
		return applyResult{}, fmt.Errorf("update %s: HEAD is detached; check out the branch to update", worktreeDir)
	}
	wantRef := "refs/heads/" + branch
	mirrorRefs, err := runner.CurrentRefs(ctx, mirrorDir)
	if err != nil {
		return applyResult{}, err
	}
	target, ok := mirrorRefs[wantRef]
	if !ok {
		return applyResult{}, fmt.Errorf("update %s: the snapshot has no %s (it publishes %s)",
			worktreeDir, wantRef, refNames(mirrorRefs))
	}
	from, err := repo.BranchCommit(branch)
	if err != nil {
		return applyResult{}, err
	}
	if from == target {
		return applyResult{Ref: wantRef, From: from, To: target, UpToDate: true}, nil
	}
	if err := installObjects(ctx, runner, mirrorDir, repo.Path(), target); err != nil {
		return applyResult{}, err
	}
	if err := repo.MergeFastForward(target); err != nil {
		return applyResult{}, err
	}
	return applyResult{Ref: wantRef, From: from, To: target}, nil
}

// installObjects copies every object reachable from want out of the mirror and
// into the working repository's object database. Objects already present are
// rewritten by git's own index-pack path, which is idempotent by content address.
func installObjects(ctx context.Context, runner *gitengine.Engine, mirrorDir, worktreeDir, want string) error {
	ids, err := runner.ReachableObjects(ctx, mirrorDir, []string{want})
	if err != nil {
		return err
	}
	pack, err := os.CreateTemp("", "got-update-*.pack")
	if err != nil {
		return fmt.Errorf("create pack for the update: %w", err)
	}
	path := pack.Name()
	defer func() { _ = os.Remove(path) }()
	if err := runner.PackObjects(ctx, mirrorDir, pack, ids); err != nil {
		_ = pack.Close()
		return err
	}
	if err := pack.Close(); err != nil {
		return fmt.Errorf("close pack for the update: %w", err)
	}
	if err := runner.IndexPack(ctx, worktreeDir, path); err != nil {
		return fmt.Errorf("install the snapshot's objects into %s: %w", worktreeDir, err)
	}
	return nil
}

// refNames lists refs for an error that has to say what the snapshot does publish.
func refNames(refs map[string]string) string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	if len(names) == 0 {
		return "no refs"
	}
	return fmt.Sprintf("%v", names)
}
