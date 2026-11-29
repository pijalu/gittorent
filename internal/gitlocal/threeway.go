// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"io"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// This file holds the machinery three-way history operations share: `Merge`
// (plan.md §6, merge commits) and `Rebase` both resolve a commit pair to a
// merged tree and write commits that canonical git must read back byte for
// byte. The merge is file-level by design: got compares content addresses and
// never invents line-level resolutions, so a path two sides changed differently
// is a conflict, refused before anything on disk moves.

// mergeEntry is one file-shaped entry of a flattened tree. The zero value is
// "absent", which is what makes the three-way rules below uniform: a deletion
// is just the missing side.
type mergeEntry struct {
	Hash plumbing.Hash
	Mode filemode.FileMode
}

// flattenTree maps every file-shaped path of a tree to its entry. Submodule
// pointers are included (mode 160000, hash = the commit) because a merge must
// carry them, but blobs are never read: identity is the content address, so
// equality is hash equality.
func (r *Repo) flattenTree(hash plumbing.Hash) (map[string]mergeEntry, error) {
	tree, err := object.GetTree(r.repo.Storer, hash)
	if err != nil {
		return nil, fmt.Errorf("read tree %s in %s: %w", hash, r.path, err)
	}
	entries := make(map[string]mergeEntry)
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		name, entry, err := walker.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("walk tree %s in %s: %w", hash, r.path, err)
		}
		if entry.Mode == filemode.Dir {
			continue // the walker recursed; the directory itself is not a file
		}
		entries[name] = mergeEntry{Hash: entry.Hash, Mode: entry.Mode}
	}
	return entries, nil
}

// threeWay merges two flattened trees over a base. The rules are git's, at
// file granularity: same on both sides wins, a side that kept the base loses
// to the side that moved, and two sides that both moved differently conflict.
// A missing side is the zero entry, so deletions fall out of the same rules.
func threeWay(base, ours, theirs map[string]mergeEntry) (map[string]mergeEntry, []string) {
	merged := make(map[string]mergeEntry, len(ours)+len(theirs))
	var conflicts []string
	paths := make(map[string]struct{}, len(base)+len(ours)+len(theirs))
	for path := range base {
		paths[path] = struct{}{}
	}
	for path := range ours {
		paths[path] = struct{}{}
	}
	for path := range theirs {
		paths[path] = struct{}{}
	}
	for path := range paths {
		b, o, t := base[path], ours[path], theirs[path]
		switch {
		case o == t:
			if o != (mergeEntry{}) {
				merged[path] = o
			}
		case b == o:
			if t != (mergeEntry{}) {
				merged[path] = t
			}
		case b == t:
			if o != (mergeEntry{}) {
				merged[path] = o
			}
		default:
			conflicts = append(conflicts, path)
		}
	}
	sort.Strings(conflicts)
	return merged, conflicts
}

// mergeDir is one level of a rebuilt tree: the file entries that live here and
// the subdirectories to recurse into.
type mergeDir struct {
	files map[string]mergeEntry
	dirs  map[string]*mergeDir
}

// writeTree writes the flattened entries back out as tree objects, bottom-up,
// sorted the way git sorts. It returns the root tree's hash.
func (r *Repo) writeTree(entries map[string]mergeEntry) (plumbing.Hash, error) {
	root, err := buildMergeDir(entries)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return r.writeTreeDir(root, "")
}

// buildMergeDir nests the flattened paths into per-directory buckets in one
// pass, so no recursion has to re-scan the whole map.
func buildMergeDir(entries map[string]mergeEntry) (*mergeDir, error) {
	root := &mergeDir{files: make(map[string]mergeEntry), dirs: make(map[string]*mergeDir)}
	for path, entry := range entries {
		dir, leaf, err := descendToLeaf(root, path)
		if err != nil {
			return nil, err
		}
		// Landing in the same bucket as a directory of that name is a corrupt
		// tree, refuse it.
		if _, isDir := dir.dirs[leaf]; isDir {
			return nil, fmt.Errorf("write tree: %q is both a file and a directory", path)
		}
		dir.files[leaf] = entry
	}
	return root, nil
}

// descendToLeaf walks a flattened path's directory segments, creating buckets
// as needed, and returns the bucket the leaf belongs in plus the leaf name.
func descendToLeaf(root *mergeDir, path string) (*mergeDir, string, error) {
	dir := root
	start := 0
	for i := 0; i < len(path); i++ {
		if path[i] != '/' {
			continue
		}
		name := path[start:i]
		if name == "" || name == "." || name == ".." {
			return nil, "", fmt.Errorf("write tree: invalid path %q", path)
		}
		if dir.dirs[name] == nil {
			dir.dirs[name] = &mergeDir{files: make(map[string]mergeEntry), dirs: make(map[string]*mergeDir)}
		}
		dir = dir.dirs[name]
		start = i + 1
	}
	leaf := path[start:]
	if leaf == "" {
		return nil, "", fmt.Errorf("write tree: path %q ends in a slash", path)
	}
	return dir, leaf, nil
}

// writeTreeDir encodes one mergeDir level as a tree object and recurses into
// its subdirectories, children first, so hashes exist before parents need them.
func (r *Repo) writeTreeDir(dir *mergeDir, path string) (plumbing.Hash, error) {
	childHashes := make(map[string]plumbing.Hash, len(dir.dirs))
	for name, child := range dir.dirs {
		hash, err := r.writeTreeDir(child, path+name+"/")
		if err != nil {
			return plumbing.ZeroHash, err
		}
		childHashes[name] = hash
	}
	tree := object.Tree{Entries: make([]object.TreeEntry, 0, len(dir.files)+len(dir.dirs))}
	for name := range dir.files {
		entry := dir.files[name]
		tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: entry.Mode, Hash: entry.Hash})
	}
	for name, hash := range childHashes {
		tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash})
	}
	sort.Slice(tree.Entries, func(i, j int) bool {
		return treeSortKey(tree.Entries[i].Name, tree.Entries[i].Mode == filemode.Dir) <
			treeSortKey(tree.Entries[j].Name, tree.Entries[j].Mode == filemode.Dir)
	})
	obj := r.repo.Storer.NewEncodedObject()
	obj.SetType(plumbing.TreeObject)
	if err := tree.Encode(obj); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("encode tree in %s: %w", r.path, err)
	}
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("store tree in %s: %w", r.path, err)
	}
	return hash, nil
}

// writeCommit stores a commit object with the given tree and parents and
// returns its hash. Merge and Rebase write commits directly instead of going
// through the worktree, because both must place a commit under parents that
// are not HEAD.
func (r *Repo) writeCommit(tree plumbing.Hash, parents []plumbing.Hash, author, committer *object.Signature, message string) (plumbing.Hash, error) {
	commit := &object.Commit{
		Author:       *author,
		Committer:    *committer,
		Message:      message,
		ParentHashes: parents,
		TreeHash:     tree,
	}
	obj := r.repo.Storer.NewEncodedObject()
	obj.SetType(plumbing.CommitObject)
	if err := commit.Encode(obj); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("encode commit in %s: %w", r.path, err)
	}
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("store commit in %s: %w", r.path, err)
	}
	return hash, nil
}

// treeSortKey is git's tree-entry ordering: directories compare as if their
// name ended in a slash, so `foo/` sorts after `foo.txt` but before `foo0`.
// Tree.Encode validates the order, and git fsck --strict checks it too.
func treeSortKey(name string, dir bool) string {
	if dir {
		return name + "/"
	}
	return name
}
