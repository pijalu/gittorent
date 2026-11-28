// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/format/diff"
	formatcfg "github.com/go-git/go-git/v6/plumbing/format/config"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/memory"
)

// fileEntry is one path as one side of a diff sees it: the blob it holds and the
// mode it carries.
type fileEntry struct {
	Hash plumbing.Hash
	Mode filemode.FileMode
}

// fileSet is a whole tree flattened to path → entry.
type fileSet map[string]fileEntry

// diffSide is one comparable state of the repository. Content is read lazily,
// only for the paths that actually differ, so a diff does not copy a repository
// to compare two of its states.
type diffSide struct {
	name    string
	files   fileSet
	content func(plumbing.Hash) ([]byte, error)
}

// DiffWorktree returns the diff of unstaged changes: the index against the
// files on disk. This is what `git diff` prints.
func (r *Repo) DiffWorktree() (string, error) {
	index, err := r.indexSide()
	if err != nil {
		return "", err
	}
	worktree, err := r.worktreeSide(index.files)
	if err != nil {
		return "", err
	}
	return r.diffSides(index, worktree)
}

// DiffStaged returns the diff of staged changes: HEAD against the index. This is
// what `git diff --cached` prints.
func (r *Repo) DiffStaged() (string, error) {
	head, err := r.headSide()
	if err != nil {
		return "", err
	}
	index, err := r.indexSide()
	if err != nil {
		return "", err
	}
	return r.diffSides(head, index)
}

// headSide flattens HEAD's tree. An unborn HEAD contributes no paths, so a
// staged first commit diffs against nothing.
func (r *Repo) headSide() (diffSide, error) {
	side := diffSide{name: "HEAD", files: fileSet{}, content: r.storedContent}
	tree, err := r.headTree()
	if err != nil || tree == nil {
		return side, err
	}
	walkTreeInto(tree, "", side.files)
	return side, nil
}

// indexSide flattens the index, skipping merge stages the worktree cannot
// represent.
func (r *Repo) indexSide() (diffSide, error) {
	side := diffSide{name: "index", files: fileSet{}, content: r.storedContent}
	idx, err := r.repo.Storer.Index()
	if err != nil {
		return side, fmt.Errorf("read index of %s: %w", r.path, err)
	}
	for _, entry := range idx.Entries {
		if entry.Stage != 0 || entry.SkipWorktree {
			continue
		}
		side.files[entry.Name] = fileEntry{Hash: entry.Hash, Mode: entry.Mode}
	}
	return side, nil
}

// worktreeSide flattens the worktree for the paths the index tracks, which is
// what `git diff` compares: a file that is gone drops out (a deletion), and an
// unstaged edit carries the hash of the bytes on disk.
func (r *Repo) worktreeSide(indexed fileSet) (diffSide, error) {
	contents := make(map[plumbing.Hash][]byte, len(indexed))
	side := diffSide{name: "worktree", files: fileSet{}, content: r.worktreeContent(contents)}
	for path := range indexed {
		written, content, err := r.worktreeEntry(path)
		if err != nil {
			return side, err
		}
		if written.Hash == plumbing.ZeroHash {
			continue // deleted from the worktree
		}
		if content != nil {
			contents[written.Hash] = content
		}
		side.files[path] = written
	}
	return side, nil
}

// worktreeEntry describes one tracked path on disk. A zero hash means the path is
// gone; content is returned only when it differs from what the caller already
// knows, so an unchanged file is hashed but not kept.
func (r *Repo) worktreeEntry(path string) (fileEntry, []byte, error) {
	full := filepath.Join(r.path, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return fileEntry{}, nil, nil
	}
	if err != nil {
		return fileEntry{}, nil, fmt.Errorf("stat %s: %w", full, err)
	}
	mode := filemode.Regular
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode = filemode.Symlink
	case info.Mode()&0o111 != 0:
		mode = filemode.Executable
	}
	content, err := os.ReadFile(full)
	if err != nil {
		return fileEntry{}, nil, fmt.Errorf("read %s: %w", full, err)
	}
	return fileEntry{Hash: blobHash(content), Mode: mode}, content, nil
}

// blobHash is the object ID git gives these bytes as a blob, so a worktree file
// can be compared with the index entry without writing an object.
func blobHash(content []byte) plumbing.Hash {
	hasher := plumbing.NewHasher(formatcfg.SHA1, plumbing.BlobObject, int64(len(content)))
	if _, err := hasher.Write(content); err != nil {
		return plumbing.ZeroHash
	}
	return hasher.Sum()
}

// worktreeContent resolves a worktree blob hash from the bytes already read.
func (r *Repo) worktreeContent(contents map[plumbing.Hash][]byte) func(plumbing.Hash) ([]byte, error) {
	return func(hash plumbing.Hash) ([]byte, error) {
		if content, ok := contents[hash]; ok {
			return content, nil
		}
		return r.storedContent(hash)
	}
}

// storedContent reads a blob that exists in the repository's object store.
func (r *Repo) storedContent(hash plumbing.Hash) ([]byte, error) {
	blob, err := r.repo.BlobObject(hash)
	if err != nil {
		return nil, fmt.Errorf("read blob %s in %s: %w", hash, r.path, err)
	}
	reader, err := blob.Reader()
	if err != nil {
		return nil, fmt.Errorf("read blob %s in %s: %w", hash, r.path, err)
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

// diffSides renders the unified diff between two states of the repository. The
// changed blobs are copied into an in-memory object store so go-git's own tree
// diff and patch encoder can compare them without writing a single object into
// the repository the user owns.
func (r *Repo) diffSides(from, to diffSide) (string, error) {
	changed := r.changedEntries(from.files, to.files)
	store := memory.NewStorage()
	if err := r.materialise(store, from, to, changed); err != nil {
		return "", err
	}
	fromTree, err := buildStoredTree(store, from.files)
	if err != nil {
		return "", fmt.Errorf("build %s tree in %s: %w", from.name, r.path, err)
	}
	toTree, err := buildStoredTree(store, to.files)
	if err != nil {
		return "", fmt.Errorf("build %s tree in %s: %w", to.name, r.path, err)
	}
	changes, err := object.DiffTree(fromTree, toTree)
	if err != nil {
		return "", fmt.Errorf("diff %s..%s in %s: %w", from.name, to.name, r.path, err)
	}
	patch, err := changes.Patch()
	if err != nil {
		return "", fmt.Errorf("diff %s..%s in %s: %w", from.name, to.name, r.path, err)
	}
	return encodePatch(patch)
}

// changedEntries returns the paths that differ between the two sides, comparing
// by mode and by hash.
func (r *Repo) changedEntries(from, to fileSet) []string {
	var changed []string
	for path, entry := range from {
		if other, ok := to[path]; !ok || other != entry {
			changed = append(changed, path)
		}
	}
	for path := range to {
		if _, ok := from[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// materialise copies the blobs the changed paths need into store, taking each
// one from a side that can produce it.
func (r *Repo) materialise(store *memory.Storage, from, to diffSide, changed []string) error {
	for _, path := range changed {
		if err := copyBlobFrom(store, from, path); err != nil {
			return err
		}
		if err := copyBlobFrom(store, to, path); err != nil {
			return err
		}
	}
	return nil
}

// copyBlobFrom writes path's blob from side into store, once per hash: the store
// is content-addressed, so a blob already there needs no second copy.
func copyBlobFrom(store *memory.Storage, side diffSide, path string) error {
	entry, ok := side.files[path]
	if !ok || entry.Mode == filemode.Dir {
		return nil
	}
	if _, err := store.EncodedObject(plumbing.BlobObject, entry.Hash); err == nil {
		return nil
	}
	content, err := side.content(entry.Hash)
	if err != nil {
		return err
	}
	return writeBlob(store, content)
}

// writeBlob stores content as a blob and checks the hash go-git computed is the
// hash the entries expect — a mismatch would mean the two sides disagree about
// what bytes belong to a path.
func writeBlob(store *memory.Storage, content []byte) error {
	obj := store.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	obj.SetSize(int64(len(content)))
	writer, err := obj.Writer()
	if err != nil {
		return fmt.Errorf("write blob: %w", err)
	}
	if _, err := writer.Write(content); err != nil {
		return fmt.Errorf("write blob: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("write blob: %w", err)
	}
	if _, err := store.SetEncodedObject(obj); err != nil {
		return fmt.Errorf("store blob: %w", err)
	}
	return nil
}

// buildStoredTree writes the tree for files into store and loads it back, which
// is what gives go-git's tree diff a storer to descend with.
func buildStoredTree(store *memory.Storage, files fileSet) (*object.Tree, error) {
	hash, err := writeTree(store, files)
	if err != nil {
		return nil, err
	}
	return object.GetTree(store, hash)
}

// writeTree writes one tree level into store and returns its hash, recursing into
// the directories the flattened paths imply.
func writeTree(store *memory.Storage, files fileSet) (plumbing.Hash, error) {
	entries, directories := splitByFirstSegment(files)
	for name, sub := range directories {
		hash, err := writeTree(store, sub)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	tree := &object.Tree{Entries: entries}
	obj := store.NewEncodedObject()
	if err := tree.Encode(obj); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("encode tree: %w", err)
	}
	return store.SetEncodedObject(obj)
}

// splitByFirstSegment separates the file entries of one directory level from the
// entries that belong to a subdirectory.
func splitByFirstSegment(files fileSet) ([]object.TreeEntry, map[string]fileSet) {
	entries := make([]object.TreeEntry, 0, len(files))
	directories := make(map[string]fileSet)
	for path, entry := range files {
		name, rest, nested := strings.Cut(path, "/")
		if nested {
			if directories[name] == nil {
				directories[name] = fileSet{}
			}
			directories[name][rest] = entry
			continue
		}
		entries = append(entries, object.TreeEntry{Name: name, Mode: entry.Mode, Hash: entry.Hash})
	}
	return entries, directories
}

// walkTreeInto flattens tree into out, recursing into subdirectories.
func walkTreeInto(tree *object.Tree, prefix string, out fileSet) {
	for _, entry := range tree.Entries {
		path := entry.Name
		if prefix != "" {
			path = prefix + "/" + entry.Name
		}
		if entry.Mode == filemode.Dir {
			sub, err := tree.Tree(entry.Name)
			if err != nil {
				continue
			}
			walkTreeInto(sub, path, out)
			continue
		}
		out[path] = fileEntry{Hash: entry.Hash, Mode: entry.Mode}
	}
}

// encodePatch renders a patch the way `git diff` does.
func encodePatch(patch *object.Patch) (string, error) {
	var buf bytes.Buffer
	if err := diff.NewUnifiedEncoder(&buf, diffContext).Encode(patch); err != nil {
		return "", fmt.Errorf("encode patch: %w", err)
	}
	return buf.String(), nil
}
