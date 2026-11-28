// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/refs"
)

// LogIntroduced walks the commits reachable from revs in parents-before-children
// order and reports, per commit, the objects its first-parent diff introduced.
//
// The attribution rule is the canonical runner's: the diff against the *first*
// parent is what counts, so a merge commit is charged for what it merged in and
// not for the history it inherits from its other parents. Trees along every
// changed path are attributed with the new-side blobs, which is what
// `git log --raw -r -t` reports.
func (b *Backend) LogIntroduced(ctx context.Context, repoDir string, revs []string) ([]gitops.LoggedCommit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(revs) == 0 {
		return nil, fmt.Errorf("list commits: no revisions requested")
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return nil, err
	}
	order, err := commitOrder(ctx, repo.Storer, revs)
	if err != nil {
		return nil, err
	}
	commits := make([]gitops.LoggedCommit, 0, len(order))
	for _, hash := range order {
		commit, err := object.GetCommit(repo.Storer, hash)
		if err != nil {
			return nil, fmt.Errorf("decode commit %s: %w", hash, err)
		}
		introduced, err := introducedObjects(repo.Storer, commit)
		if err != nil {
			return nil, err
		}
		commits = append(commits, gitops.LoggedCommit{
			OID:     hash.String(),
			Tree:    commit.TreeHash.String(),
			Objects: introduced,
		})
	}
	if len(commits) == 0 {
		return nil, fmt.Errorf("no commits reachable from %v", revs)
	}
	return commits, nil
}

// commitOrder returns every commit reachable from revs with parents before
// children, visiting revs and each commit's parents in a fixed order so two
// runs over the same repository agree.
func commitOrder(ctx context.Context, st storer.Storer, revs []string) ([]plumbing.Hash, error) {
	order := &commitWalk{st: st, seen: make(map[plumbing.Hash]bool)}
	for _, rev := range revs {
		hash, err := resolveCommit(st, rev)
		if err != nil {
			return nil, err
		}
		if err := order.visit(ctx, hash); err != nil {
			return nil, err
		}
	}
	return order.order, nil
}

// commitWalk accumulates one parents-before-children ordering.
type commitWalk struct {
	st    storer.Storer
	seen  map[plumbing.Hash]bool
	order []plumbing.Hash
}

// visit appends hash after everything it descends from.
func (w *commitWalk) visit(ctx context.Context, hash plumbing.Hash) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.seen[hash] {
		return nil
	}
	w.seen[hash] = true
	commit, err := object.GetCommit(w.st, hash)
	if err != nil {
		return fmt.Errorf("decode commit %s: %w", hash, err)
	}
	for _, parent := range commit.ParentHashes {
		if err := w.visit(ctx, parent); err != nil {
			return err
		}
	}
	w.order = append(w.order, hash)
	return nil
}

// resolveCommit resolves a ref name or object id to the commit it names,
// peeling annotated tags the way rev-parse does.
func resolveCommit(st storer.Storer, rev string) (plumbing.Hash, error) {
	hash, err := resolveObject(st, rev)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	obj, err := st.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("read revision %q: %w", rev, err)
	}
	switch obj.Type() {
	case plumbing.CommitObject:
		return hash, nil
	case plumbing.TagObject:
		commit, err := object.GetCommit(st, hash)
		if err == nil {
			return commit.Hash, nil
		}
		tag, err := object.GetTag(st, hash)
		if err != nil {
			return plumbing.ZeroHash, fmt.Errorf("decode tag %q: %w", rev, err)
		}
		return resolveCommit(st, tag.Target.String())
	default:
		return plumbing.ZeroHash, fmt.Errorf("revision %q names a %s, not a commit", rev, obj.Type())
	}
}

// resolveObject resolves a ref name or a full object id.
func resolveObject(st storer.Storer, rev string) (plumbing.Hash, error) {
	if refs.ValidOID(rev) {
		return plumbing.NewHash(rev), nil
	}
	ref, err := st.Reference(plumbing.ReferenceName(rev))
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("resolve revision %q: %w", rev, err)
	}
	if ref.Type() != plumbing.HashReference {
		return plumbing.ZeroHash, fmt.Errorf("resolve revision %q: symbolic ref did not resolve", rev)
	}
	return ref.Hash(), nil
}

// introducedObjects lists the objects a commit's first-parent diff introduced:
// the new-side trees along every changed path and the new-side blobs, in a
// stable depth-first order.
func introducedObjects(st storer.Storer, commit *object.Commit) ([]string, error) {
	var objects []string
	seen := make(map[plumbing.Hash]bool)
	if len(commit.ParentHashes) == 0 {
		if err := addTreeContents(st, commit.TreeHash, &objects, seen); err != nil {
			return nil, err
		}
		return objects, nil
	}
	parent, err := object.GetCommit(st, commit.ParentHashes[0])
	if err != nil {
		return nil, fmt.Errorf("decode first parent %s: %w", commit.ParentHashes[0], err)
	}
	if err := diffTrees(st, parent.TreeHash, commit.TreeHash, &objects, seen); err != nil {
		return nil, err
	}
	return objects, nil
}

// diffTrees appends the new-side objects that differ between two trees.
func diffTrees(st storer.Storer, oldHash, newHash plumbing.Hash, out *[]string, seen map[plumbing.Hash]bool) error {
	if oldHash == newHash {
		return nil
	}
	oldTree, err := treeOrNil(st, oldHash)
	if err != nil {
		return err
	}
	newTree, err := treeOrNil(st, newHash)
	if err != nil {
		return err
	}
	for _, entry := range newTree.Entries {
		if err := diffEntry(st, findEntry(oldTree, entry.Name), entry, out, seen); err != nil {
			return err
		}
	}
	return nil
}

// diffEntry appends what one entry contributed: a changed subtree's contents, or
// the entry itself when it is new or modified.
func diffEntry(st storer.Storer, old *object.TreeEntry, entry object.TreeEntry, out *[]string, seen map[plumbing.Hash]bool) error {
	if old != nil {
		if old.Mode == filemode.Dir && entry.Mode == filemode.Dir {
			return diffTrees(st, old.Hash, entry.Hash, out, seen)
		}
		if old.Hash == entry.Hash && old.Mode == entry.Mode {
			return nil
		}
	}
	return addEntry(st, entry, out, seen)
}

// addEntry appends one new-side entry and, for a directory, everything under it.
func addEntry(st storer.Storer, entry object.TreeEntry, out *[]string, seen map[plumbing.Hash]bool) error {
	if entry.Mode == filemode.Submodule {
		return nil // gitlinks live in another repository; got never publishes them
	}
	if entry.Mode != filemode.Dir {
		appendObject(entry.Hash, out, seen)
		return nil
	}
	return addTreeContents(st, entry.Hash, out, seen)
}

// addTreeContents appends a subtree and every object beneath it.
func addTreeContents(st storer.Storer, hash plumbing.Hash, out *[]string, seen map[plumbing.Hash]bool) error {
	if hash.IsZero() {
		return nil
	}
	appendObject(hash, out, seen)
	tree, err := treeOrNil(st, hash)
	if err != nil {
		return err
	}
	for _, entry := range tree.Entries {
		if err := addEntry(st, entry, out, seen); err != nil {
			return err
		}
	}
	return nil
}

// appendObject records an object id once, keeping the first mention.
func appendObject(hash plumbing.Hash, out *[]string, seen map[plumbing.Hash]bool) {
	if hash.IsZero() || seen[hash] {
		return
	}
	seen[hash] = true
	*out = append(*out, hash.String())
}

// treeOrNil decodes a tree, treating a zero hash as the empty tree.
func treeOrNil(st storer.Storer, hash plumbing.Hash) (*object.Tree, error) {
	if hash.IsZero() {
		return &object.Tree{}, nil
	}
	tree, err := object.GetTree(st, hash)
	if err != nil {
		return nil, fmt.Errorf("decode tree %s: %w", hash, err)
	}
	return tree, nil
}

// findEntry returns the entry with the given name, or nil.
func findEntry(tree *object.Tree, name string) *object.TreeEntry {
	if tree == nil {
		return nil
	}
	for i := range tree.Entries {
		if tree.Entries[i].Name == name {
			return &tree.Entries[i]
		}
	}
	return nil
}

// ReachableObjects lists every object reachable from revs, including annotated
// tag objects, as a set for attribution checks.
func (b *Backend) ReachableObjects(ctx context.Context, repoDir string, revs []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(revs) == 0 {
		return nil, fmt.Errorf("list objects: no revisions requested")
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return nil, err
	}
	seen := make(map[plumbing.Hash]bool)
	var ids []string
	for _, rev := range revs {
		hash, err := resolveObject(repo.Storer, rev)
		if err != nil {
			return nil, err
		}
		if err := collectObjects(ctx, repo.Storer, hash, &ids, seen); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// collectObjects walks the object graph in a stable order, appending every
// object id it reaches exactly once.
func collectObjects(ctx context.Context, st storer.Storer, hash plumbing.Hash, ids *[]string, seen map[plumbing.Hash]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if hash.IsZero() || seen[hash] {
		return nil
	}
	obj, err := st.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return fmt.Errorf("read object %s: %w", hash, err)
	}
	switch obj.Type() {
	case plumbing.CommitObject:
		return collectCommit(ctx, st, hash, ids, seen)
	case plumbing.TreeObject:
		return collectTree(ctx, st, hash, ids, seen)
	case plumbing.TagObject:
		return collectTag(ctx, st, hash, ids, seen)
	default:
		appendObject(hash, ids, seen)
		return nil
	}
}

// collectCommit appends a commit, then its parents and its tree.
func collectCommit(ctx context.Context, st storer.Storer, hash plumbing.Hash, ids *[]string, seen map[plumbing.Hash]bool) error {
	commit, err := object.GetCommit(st, hash)
	if err != nil {
		return fmt.Errorf("decode commit %s: %w", hash, err)
	}
	appendObject(hash, ids, seen)
	for _, parent := range commit.ParentHashes {
		if err := collectObjects(ctx, st, parent, ids, seen); err != nil {
			return err
		}
	}
	return collectObjects(ctx, st, commit.TreeHash, ids, seen)
}

// collectTree appends a tree, then every entry beneath it.
func collectTree(ctx context.Context, st storer.Storer, hash plumbing.Hash, ids *[]string, seen map[plumbing.Hash]bool) error {
	appendObject(hash, ids, seen)
	tree, err := object.GetTree(st, hash)
	if err != nil {
		return fmt.Errorf("decode tree %s: %w", hash, err)
	}
	for _, entry := range tree.Entries {
		if entry.Mode == filemode.Submodule {
			continue
		}
		if err := collectObjects(ctx, st, entry.Hash, ids, seen); err != nil {
			return err
		}
	}
	return nil
}

// collectTag appends an annotated tag and what it points at.
func collectTag(ctx context.Context, st storer.Storer, hash plumbing.Hash, ids *[]string, seen map[plumbing.Hash]bool) error {
	tag, err := object.GetTag(st, hash)
	if err != nil {
		return fmt.Errorf("decode tag %s: %w", hash, err)
	}
	appendObject(hash, ids, seen)
	return collectObjects(ctx, st, tag.Target, ids, seen)
}
