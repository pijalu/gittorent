// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	formatcfg "github.com/go-git/go-git/v6/plumbing/format/config"
	"github.com/go-git/go-git/v6/plumbing/format/packfile"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/pijalu/gittorent/internal/refs"
)

// packWindow is the delta-compression window used when building a chunk pack.
// It matches the `--window=10` the canonical runner pins, so both engines make
// the same kind of pack (deltas over a ten-object sliding window).
const packWindow = 10

// PackObjects writes a self-contained pack of exactly ids to out.
//
// Self-contained is a property of the object list, not of the encoder: the
// planner hands over every object a chunk needs, so no delta can reference a
// base outside the pack. The engine keeps the same determinism guarantee the
// canonical runner has — the same ids in the same order produce the same bytes
// — but the bytes themselves are the engine's own, which is why a publication
// always signs the digests it produced.
func (b *Backend) PackObjects(ctx context.Context, repoDir string, out io.Writer, ids []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("pack objects: empty object list")
	}
	hashes := make([]plumbing.Hash, 0, len(ids))
	for _, id := range ids {
		if !refs.ValidOID(id) {
			return fmt.Errorf("pack objects: invalid object id %q", id)
		}
		hashes = append(hashes, plumbing.NewHash(id))
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return err
	}
	// useRefDeltas=false emits ofs-deltas, matching `pack-objects
	// --delta-base-offset`: the base lives in the same pack at a known offset.
	encoder := packfile.NewEncoder(out, repo.Storer, false)
	if _, err := encoder.Encode(hashes, packWindow); err != nil {
		return fmt.Errorf("pack %d objects: %w", len(ids), err)
	}
	return nil
}

// IndexPack installs one self-contained pack file into repoDir's object
// database. A thin pack is rejected by the parser: a delta whose base is
// neither in the pack nor in the repository cannot be resolved, and published
// chunks never reference objects that live outside themselves.
func (b *Backend) IndexPack(ctx context.Context, repoDir, packPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return err
	}
	file, err := os.Open(packPath)
	if err != nil {
		return fmt.Errorf("open chunk %s: %w", packPath, err)
	}
	defer func() { _ = file.Close() }()
	parser := packfile.NewParser(file, packfile.WithStorage(repo.Storer))
	if _, err := parser.Parse(); err != nil {
		return fmt.Errorf("index chunk %s: %w", packPath, err)
	}
	return nil
}

// Fsck verifies object and ref integrity the way `git fsck --strict` does:
// every ref must resolve, every object reachable from it must decode, the
// decoded content must hash back to the id it is stored under, and the
// content must satisfy git's strict format rules (canonical tree modes,
// sorted trees, sane commit and tag headers) — see fsck_strict.go. That is
// the part of the check a published chunk can break — a truncated object,
// a mis-hash, or a well-hashed object git would refuse — checked without a
// git binary.
func (b *Backend) Fsck(ctx context.Context, repoDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return err
	}
	roots, err := fsckRoots(repo.Storer)
	if err != nil {
		return err
	}
	seen := make(map[plumbing.Hash]bool, 128)
	for _, root := range roots {
		if err := checkObject(ctx, repo.Storer, root, seen); err != nil {
			return fmt.Errorf("fsck %s: %w", repoDir, err)
		}
	}
	return nil
}

// fsckRoots collects every object id a ref names, including HEAD and the
// non-published namespaces, so a broken ref cannot hide from the check.
func fsckRoots(st storer.Storer) ([]plumbing.Hash, error) {
	iter, err := st.IterReferences()
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	defer iter.Close()
	var roots []plumbing.Hash
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() == plumbing.HashReference {
			roots = append(roots, ref.Hash())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	return roots, nil
}

// checkObject verifies one object and everything it points at.
func checkObject(ctx context.Context, st storer.Storer, hash plumbing.Hash, seen map[plumbing.Hash]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if seen[hash] {
		return nil
	}
	seen[hash] = true
	content, err := verifyObject(st, hash)
	if err != nil {
		return err
	}
	if err := strictObject(objType(st, hash), hash, content); err != nil {
		return err
	}
	return walkObjectChildren(ctx, st, hash, seen)
}

// verifyObject reads one object's full content and checks that it hashes back
// to the id it is stored under. The content is returned so the strict format
// checks in fsck_strict.go can inspect the exact stored bytes.
func verifyObject(st storer.Storer, hash plumbing.Hash) ([]byte, error) {
	obj, err := st.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return nil, fmt.Errorf("object %s is missing or unreadable: %w", hash, err)
	}
	hasher := plumbing.NewHasher(formatcfg.DefaultObjectFormat, obj.Type(), obj.Size())
	reader, err := obj.Reader()
	if err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	defer func() { _ = reader.Close() }()
	content, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	if _, err := hasher.Write(content); err != nil {
		return nil, fmt.Errorf("read object %s: %w", hash, err)
	}
	if got := hasher.Sum(); got != hash {
		return nil, fmt.Errorf("object %s hashes to %s; the stored content is corrupt", hash, got)
	}
	return content, nil
}

// objType reports an object's stored type without re-reading its content.
func objType(st storer.Storer, hash plumbing.Hash) plumbing.ObjectType {
	obj, err := st.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return plumbing.AnyObject
	}
	return obj.Type()
}

// walkObjectChildren recurses into the object types that carry references.
func walkObjectChildren(ctx context.Context, st storer.Storer, hash plumbing.Hash, seen map[plumbing.Hash]bool) error {
	obj, err := st.EncodedObject(plumbing.AnyObject, hash)
	if err != nil {
		return fmt.Errorf("object %s is missing or unreadable: %w", hash, err)
	}
	switch obj.Type() {
	case plumbing.CommitObject:
		return walkCommitChildren(ctx, st, hash, seen)
	case plumbing.TreeObject:
		return walkTreeChildren(ctx, st, hash, seen)
	case plumbing.TagObject:
		return walkTagChildren(ctx, st, hash, seen)
	case plumbing.BlobObject:
		return nil
	default:
		return fmt.Errorf("object %s has unsupported type %s", hash, obj.Type())
	}
}

// walkCommitChildren checks a commit's parents and its root tree.
func walkCommitChildren(ctx context.Context, st storer.Storer, hash plumbing.Hash, seen map[plumbing.Hash]bool) error {
	commit, err := object.GetCommit(st, hash)
	if err != nil {
		return fmt.Errorf("decode commit %s: %w", hash, err)
	}
	for _, parent := range commit.ParentHashes {
		if err := checkObject(ctx, st, parent, seen); err != nil {
			return err
		}
	}
	return checkObject(ctx, st, commit.TreeHash, seen)
}

// walkTreeChildren checks every entry of a tree, skipping gitlinks: a submodule
// commit lives in another repository and is not got's to verify.
func walkTreeChildren(ctx context.Context, st storer.Storer, hash plumbing.Hash, seen map[plumbing.Hash]bool) error {
	tree, err := object.GetTree(st, hash)
	if err != nil {
		return fmt.Errorf("decode tree %s: %w", hash, err)
	}
	for _, entry := range tree.Entries {
		if entry.Mode == filemode.Submodule {
			continue
		}
		if err := checkObject(ctx, st, entry.Hash, seen); err != nil {
			return err
		}
	}
	return nil
}

// walkTagChildren checks what an annotated tag points at.
func walkTagChildren(ctx context.Context, st storer.Storer, hash plumbing.Hash, seen map[plumbing.Hash]bool) error {
	tag, err := object.GetTag(st, hash)
	if err != nil {
		return fmt.Errorf("decode tag %s: %w", hash, err)
	}
	return checkObject(ctx, st, tag.Target, seen)
}

// ObjectSizes maps every requested object id to its uncompressed size, the
// number `git cat-file --batch-check` reports as %(objectsize).
func (b *Backend) ObjectSizes(ctx context.Context, repoDir string, ids []string) (map[string]int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sizes := make(map[string]int64, len(ids))
	if len(ids) == 0 {
		return sizes, nil
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !refs.ValidOID(id) {
			return nil, fmt.Errorf("object size: invalid object id %q", id)
		}
		obj, err := repo.Storer.EncodedObject(plumbing.AnyObject, plumbing.NewHash(id))
		if err != nil {
			return nil, fmt.Errorf("object size of %s: %w", id, err)
		}
		sizes[id] = obj.Size()
	}
	return sizes, nil
}

// HasObject reports whether repoDir contains the object oid.
func (b *Backend) HasObject(ctx context.Context, repoDir, oid string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !refs.ValidOID(oid) {
		return false, fmt.Errorf("invalid object id %q", oid)
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return false, err
	}
	_, err = repo.Storer.EncodedObject(plumbing.AnyObject, plumbing.NewHash(oid))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, plumbing.ErrObjectNotFound):
		return false, nil
	default:
		return false, err
	}
}
