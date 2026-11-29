// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// MergeFastForward moves the current branch to ref when that move only adds
// commits, the way `git merge --ff-only` does. A ref that is an ancestor of
// HEAD is already contained and succeeds without moving anything, reported
// as UpToDate. Anything else is refused with the reason: a diverged branch
// needs a decision, which is what Merge and Rebase are for.
func (r *Repo) MergeFastForward(ref string) (MergeResult, error) {
	branch, err := r.CurrentBranch()
	if err != nil {
		return MergeResult{}, err
	}
	if branch == "" {
		return MergeResult{}, fmt.Errorf("merge %q in %s: HEAD is detached; check out the branch to fast-forward", ref, r.path)
	}
	current, err := r.commit("HEAD")
	if err != nil {
		return MergeResult{}, err
	}
	target, err := r.commit(ref)
	if err != nil {
		return MergeResult{}, err
	}
	contained, err := target.IsAncestor(current)
	if err != nil {
		return MergeResult{}, fmt.Errorf("merge %q in %s: compare histories: %w", ref, r.path, err)
	}
	if contained {
		return MergeResult{Branch: branch, From: current.Hash.String(), To: current.Hash.String(), UpToDate: true}, nil
	}
	fastForward, err := current.IsAncestor(target)
	if err != nil {
		return MergeResult{}, fmt.Errorf("merge %q in %s: compare histories: %w", ref, r.path, err)
	}
	if !fastForward {
		return MergeResult{}, r.divergedError(ref, branch)
	}
	if err := r.moveBranchTo(branch, current.Hash, target.Hash); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{Branch: branch, From: current.Hash.String(), To: target.Hash.String(), FastForward: true}, nil
}

// RecordOriginTip records the newest snapshot tip of origin's branch as the
// remote-tracking ref `refs/remotes/origin/<branch>`, the place both `got
// rebase` and git users look after a fetch. Writing it here is what makes the
// ref exist for clones got created without a git binary, which never ran a
// real fetch.
func (r *Repo) RecordOriginTip(branch, commit string) error {
	ref := plumbing.NewRemoteReferenceName("origin", branch)
	hash, ok := plumbing.FromHex(commit)
	if !ok {
		return fmt.Errorf("record origin tip in %s: %q is not a commit id", r.path, commit)
	}
	if err := r.repo.Storer.SetReference(plumbing.NewHashReference(ref, hash)); err != nil {
		return fmt.Errorf("record origin tip in %s: %w", r.path, err)
	}
	return nil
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

// MergeResult says what a Merge did.
type MergeResult struct {
	// Branch is the branch the merge landed on.
	Branch string
	// From and To are the commit ids before and after.
	From string
	To   string
	// FastForward reports that the merge was a fast-forward, no commit made.
	FastForward bool
	// UpToDate reports that the branch already contained the target.
	UpToDate bool
}

// Merge merges ref into the current branch. Fast-forwards and up-to-date
// branches behave like MergeFastForward; a diverged history is merged with a
// merge commit built from a three-way tree merge.
//
// The merge is file-level: got compares content addresses and never invents a
// line-level resolution, so a path both sides changed differently is a
// conflict, refused before the branch or the worktree moves. Tracked changes
// in the worktree are refused too — an untracked file is tolerated, exactly
// like an untracked file git would not overwrite.
func (r *Repo) Merge(ref string) (MergeResult, error) {
	branch, current, target, result, done, err := r.mergePrelude(ref)
	if err != nil || done {
		return result, err
	}
	if err := r.requireCleanWorktree("merge", ref); err != nil {
		return MergeResult{}, err
	}
	merged, err := r.mergeCommits(current, target, ref, branch)
	if err != nil {
		return MergeResult{}, err
	}
	if err := r.moveBranchTo(branch, current.Hash, merged); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{Branch: branch, From: current.Hash.String(), To: merged.String()}, nil
}

// mergePrelude resolves the branch, HEAD and the merge target, and answers the
// two easy cases so Merge only handles the diverged one: up to date (the
// target is already contained) and fast-forward (the branch is behind), which
// is MergeFastForward's move.
func (r *Repo) mergePrelude(ref string) (branch string, current, target *object.Commit, result MergeResult, done bool, err error) {
	branch, err = r.CurrentBranch()
	if err != nil {
		return "", nil, nil, MergeResult{}, false, err
	}
	if branch == "" {
		return "", nil, nil, MergeResult{}, false, fmt.Errorf("merge %q in %s: HEAD is detached; check out the branch to merge", ref, r.path)
	}
	current, err = r.commit("HEAD")
	if err != nil {
		return "", nil, nil, MergeResult{}, false, err
	}
	target, err = r.commit(ref)
	if err != nil {
		return "", nil, nil, MergeResult{}, false, err
	}
	contained, err := target.IsAncestor(current)
	if err != nil {
		return "", nil, nil, MergeResult{}, false, fmt.Errorf("merge %q in %s: compare histories: %w", ref, r.path, err)
	}
	if contained {
		return branch, current, target, MergeResult{Branch: branch, From: current.Hash.String(), To: current.Hash.String(), UpToDate: true}, true, nil
	}
	fastForward, err := current.IsAncestor(target)
	if err != nil {
		return "", nil, nil, MergeResult{}, false, fmt.Errorf("merge %q in %s: compare histories: %w", ref, r.path, err)
	}
	if fastForward {
		result, err := r.MergeFastForward(ref)
		return branch, current, target, result, true, err
	}
	return branch, current, target, MergeResult{}, false, nil
}

// mergeCommits computes the three-way merge of two commits and writes the
// merge commit, leaving branch and worktree untouched.
func (r *Repo) mergeCommits(current, target *object.Commit, ref, branch string) (plumbing.Hash, error) {
	bases, err := current.MergeBase(target)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("merge %q in %s: find the merge base: %w", ref, r.path, err)
	}
	if len(bases) == 0 {
		return plumbing.ZeroHash, fmt.Errorf("merge %q in %s: the histories share no common ancestor and unrelated histories are not merged", ref, r.path)
	}
	base, ours, theirs, err := r.flattenedTrees(bases[0], current, target)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	merged, conflicts := threeWay(base, ours, theirs)
	if len(conflicts) > 0 {
		return plumbing.ZeroHash, conflictError("merge", ref, r.path, conflicts)
	}
	sig, err := r.signature(nil, time.Now())
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tree, err := r.writeTree(merged)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	message, err := r.mergeMessage(ref, target)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return r.writeCommit(tree, []plumbing.Hash{current.Hash, target.Hash}, sig, sig, message)
}

// flattenedTrees reads the three trees a three-way merge needs.
func (r *Repo) flattenedTrees(base, ours, theirs *object.Commit) (baseEntries, ourEntries, theirEntries map[string]mergeEntry, err error) {
	baseTree, err := base.Tree()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the merge base tree in %s: %w", r.path, err)
	}
	ourTree, err := ours.Tree()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the current tree in %s: %w", r.path, err)
	}
	theirTree, err := theirs.Tree()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the target tree in %s: %w", r.path, err)
	}
	if baseEntries, err = r.flattenTree(baseTree.Hash); err != nil {
		return nil, nil, nil, err
	}
	if ourEntries, err = r.flattenTree(ourTree.Hash); err != nil {
		return nil, nil, nil, err
	}
	if theirEntries, err = r.flattenTree(theirTree.Hash); err != nil {
		return nil, nil, nil, err
	}
	return baseEntries, ourEntries, theirEntries, nil
}

// divergedError is the refusal both fast-forward-only paths share. It is typed
// so a caller that adds context (pull names `got pull --merge`, not `got merge
// <hash>`) can recognise it with errors.As and reword the remedies.
type NotFastForwardError struct {
	// Ref is what was being merged.
	Ref string
	// Branch is the local branch the merge would have moved.
	Branch string
	// Path is the repository the refusal happened in.
	Path string
}

func (e *NotFastForwardError) Error() string {
	return fmt.Sprintf("merge %q in %s: not a fast-forward — %s and %q have diverged", e.Ref, e.Path, e.Branch, e.Ref)
}

// divergedError reports the refusal both fast-forward-only paths share.
func (r *Repo) divergedError(ref, branch string) error {
	return &NotFastForwardError{Ref: ref, Branch: branch, Path: r.path}
}

// requireCleanWorktree refuses a history operation while tracked files carry
// uncommitted changes. Untracked files are tolerated: no merge or rebase of
// tracked paths can rewrite them unless the incoming tree adds the same path,
// and moveBranchTo fails loudly and rolls back in that case.
func (r *Repo) requireCleanWorktree(op, ref string) error {
	status, err := r.Status()
	if err != nil {
		return err
	}
	var dirty []string
	for _, line := range status {
		if len(line) < 2 || line[:2] == "??" {
			continue
		}
		dirty = append(dirty, line)
	}
	if len(dirty) == 0 {
		return nil
	}
	shown := dirty
	if len(shown) > 3 {
		shown = shown[:3]
	}
	return fmt.Errorf("%s %q in %s: the worktree has uncommitted changes (%s%s); commit them first — got has no stash",
		op, ref, r.path, strings.Join(shown, ", "), moreSuffix(dirty, 3))
}

// conflictError names every conflicting path and says what the user can do,
// since got merges files, not lines.
func conflictError(op, ref, path string, conflicts []string) error {
	shown := conflicts
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return fmt.Errorf("%s %q in %s: %d path(s) changed on both sides (%s%s); got merges whole files, not lines — resolve by taking one side with git when it is installed, or replay your side onto the other with 'got rebase'",
		op, ref, path, len(conflicts), strings.Join(shown, ", "), moreSuffix(conflicts, 5))
}

// moreSuffix is " and N more" when a list was truncated for display.
func moreSuffix(list []string, shown int) string {
	if len(list) > shown {
		return fmt.Sprintf(" and %d more", len(list)-shown)
	}
	return ""
}

// mergeMessage builds the message a merge commit carries, using git's phrasing
// so `git log` output is familiar: branch refs, remote-tracking refs and bare
// commits each get their usual wording.
func (r *Repo) mergeMessage(ref string, target *object.Commit) (string, error) {
	if _, err := r.BranchCommit(ref); err == nil {
		return fmt.Sprintf("Merge branch '%s'\n", ref), nil
	}
	if strings.HasPrefix(ref, "refs/remotes/") || strings.HasPrefix(ref, "origin/") {
		name := strings.TrimPrefix(ref, "refs/remotes/")
		return fmt.Sprintf("Merge remote-tracking branch '%s'\n", name), nil
	}
	if ref == "HEAD" {
		return fmt.Sprintf("Merge commit '%s'\n", target.Hash.String()[:7]), nil
	}
	// A raw hash or an expression: git says "commit".
	return fmt.Sprintf("Merge commit '%s'\n", target.Hash.String()[:7]), nil
}
