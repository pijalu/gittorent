// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"os"
)

// runRebase replays the current branch's own commits onto an upstream ref.
//
// The workflow it serves is a fork tracking its upstream: the fork commits its
// own work, the upstream publishes new snapshots, and `got pull` refuses a
// diverged branch because replaying or merging is a decision. `got pull
// --merge` makes that decision with a merge commit; `got rebase` makes it by
// rewriting the fork's commits on top of the upstream tip. The upstream ref
// is left behind by the refused pull itself, at refs/remotes/origin/<branch>.
func runRebase(args []string) error {
	fs := newFlagSet("rebase")
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	upstream := fs.Arg(0)
	if upstream == "" {
		branch, err := repo.CurrentBranch()
		if err != nil {
			return err
		}
		if branch == "" {
			return errors.New("rebase needs an upstream ref, and HEAD is detached")
		}
		upstream = "refs/remotes/origin/" + branch
		if _, err := repo.ResolveCommit(upstream); err != nil {
			return fmt.Errorf("rebase needs an upstream ref: no %s yet — run 'got pull' first (even a refused one records the snapshot tip), or name the ref to rebase onto", upstream)
		}
	}
	result, err := repo.Rebase(upstream)
	if err != nil {
		return err
	}
	switch {
	case result.UpToDate:
		fmt.Fprintln(os.Stdout, "Already up to date.")
	case result.Replayed == 0 && result.Skipped > 0:
		fmt.Fprintln(os.Stdout, "Every commit was already contained upstream; nothing to replay.")
		fmt.Fprintf(os.Stdout, "fast-forwarded to %s\n", upstream)
	default:
		fmt.Fprintf(os.Stdout, "rebased %d commit(s) onto %s\n", result.Replayed, shortCommit(result.To))
		if result.Skipped > 0 {
			fmt.Fprintf(os.Stdout, "skipped %d commit(s) already contained upstream\n", result.Skipped)
		}
	}
	return nil
}
