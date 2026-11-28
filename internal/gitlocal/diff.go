// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"errors"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// diffContext is the number of unchanged lines printed around each hunk, the
// same default canonical git uses.
const diffContext = 3

// Diff returns the unified diff between two revisions, in `git diff` shape:
// a/ and b/ prefixes, file headers, three lines of context. An empty from is the
// first parent of to — so Diff("", "HEAD") is "what the last commit changed" —
// and an empty to is HEAD. A root commit diffs against nothing.
//
// The worktree and the index are reported by DiffWorktree and DiffStaged.
func (r *Repo) Diff(from, to string) (string, error) {
	fromTree, toTree, err := r.diffTrees(from, to)
	if err != nil {
		return "", err
	}
	changes, err := object.DiffTree(fromTree, toTree)
	if err != nil {
		return "", fmt.Errorf("diff %s..%s in %s: %w", revName(from), revName(to), r.path, err)
	}
	patch, err := changes.Patch()
	if err != nil {
		return "", fmt.Errorf("diff %s..%s in %s: %w", revName(from), revName(to), r.path, err)
	}
	return encodePatch(patch)
}

// Show returns one commit as `git show` prints it: the commit header, the message
// indented, then the patch against the first parent.
func (r *Repo) Show(rev string) (string, error) {
	commit, err := r.commit(revName(rev))
	if err != nil {
		return "", err
	}
	patch, err := r.Diff("", revName(rev))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "commit %s\nAuthor: %s <%s>\nDate:   %s\n\n",
		commit.Hash, commit.Author.Name, commit.Author.Email,
		commit.Committer.When.Format("2006-01-02 15:04:05 -0700"))
	for _, line := range strings.Split(strings.TrimRight(commit.Message, "\n"), "\n") {
		fmt.Fprintf(&out, "    %s\n", line)
	}
	out.WriteString("\n")
	out.WriteString(patch)
	return out.String(), nil
}

// headTree returns HEAD's tree, or nil when HEAD is unborn.
func (r *Repo) headTree() (*object.Tree, error) {
	ref, commit, err := r.Head()
	if err != nil {
		return nil, err
	}
	if ref == "" && commit == "" {
		return nil, nil
	}
	return r.treeOf("HEAD")
}

// diffTrees resolves both sides of a Diff call to trees.
func (r *Repo) diffTrees(from, to string) (fromTree, toTree *object.Tree, err error) {
	toCommit, err := r.commit(revName(to))
	if err != nil {
		return nil, nil, err
	}
	if toTree, err = toCommit.Tree(); err != nil {
		return nil, nil, fmt.Errorf("tree of %s in %s: %w", revName(to), r.path, err)
	}
	if from != "" {
		if fromTree, err = r.treeOf(from); err != nil {
			return nil, nil, err
		}
		return fromTree, toTree, nil
	}
	parent, err := toCommit.Parent(0)
	if errors.Is(err, object.ErrParentNotFound) {
		// A root commit has nothing behind it: diffing against the empty tree is
		// what `git show` does, and object.DiffTree accepts a nil tree for it.
		return nil, toTree, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("first parent of %s in %s: %w", revName(to), r.path, err)
	}
	if fromTree, err = parent.Tree(); err != nil {
		return nil, nil, fmt.Errorf("tree of parent in %s: %w", r.path, err)
	}
	return fromTree, toTree, nil
}

// treeOf resolves a revision to its tree.
func (r *Repo) treeOf(rev string) (*object.Tree, error) {
	c, err := r.commit(rev)
	if err != nil {
		return nil, err
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, fmt.Errorf("tree of %s in %s: %w", rev, r.path, err)
	}
	return tree, nil
}

// commit resolves a revision name to the commit it denotes, peeling annotated
// tags: `git diff v1` means the commit the tag points at.
func (r *Repo) commit(rev string) (*object.Commit, error) {
	hash, err := r.resolveRev(rev)
	if err != nil {
		return nil, err
	}
	if c, err := r.repo.CommitObject(hash); err == nil {
		return c, nil
	}
	tag, err := r.repo.TagObject(hash)
	if err != nil {
		return nil, fmt.Errorf("resolve %q in %s: not a commit or annotated tag", rev, r.path)
	}
	c, err := tag.Commit()
	if err != nil {
		return nil, fmt.Errorf("peel tag %q in %s: %w", rev, r.path, err)
	}
	return c, nil
}

// resolveRev resolves a revision expression — a branch, tag, full or abbreviated
// hash, or a rev-parse expression such as HEAD~2.
func (r *Repo) resolveRev(rev string) (plumbing.Hash, error) {
	if rev == "" {
		rev = "HEAD"
	}
	hash, err := r.repo.ResolveRevision(plumbing.Revision(rev))
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("resolve %q in %s: %w", rev, r.path, err)
	}
	return *hash, nil
}

// revName is the revision expression with its default made explicit, so an error
// says "HEAD" rather than an empty string.
func revName(rev string) string {
	if rev == "" {
		return "HEAD"
	}
	return rev
}
