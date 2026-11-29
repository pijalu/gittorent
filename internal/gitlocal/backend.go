// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/refs"
)

// Backend answers gitops.Ops on go-git, so publish, resolve and clone work on a
// machine with no `git` binary at all.
//
// It is deliberately the same contract the canonical runner implements in
// internal/gitx: the pipeline above never learns which one answered. What
// differs is byte identity — go-git's delta selection is not Git's, so the same
// object set packed by the two engines yields different (equally valid) pack
// bytes, and therefore different chunk names. A publication is internally
// consistent either way because the snapshot signs the digests it produced.
type Backend struct{}

// NewBackend returns the go-git engine.
func NewBackend() *Backend { return &Backend{} }

var _ gitops.Ops = (*Backend)(nil)

// ErrEmptyRepository reports a repository with no published refs.
var ErrEmptyRepository = fmt.Errorf("repository has no refs in the published namespaces")

// Repository is a repository opened through the go-git backend.
type Repository struct {
	gitDir string
	bare   bool
	repo   *git.Repository
}

var _ gitops.Repo = (*Repository)(nil)

// GitDir is the absolute Git directory (the repository itself when bare).
func (r *Repository) GitDir() string { return r.gitDir }

// Bare reports whether the repository has no worktree.
func (r *Repository) Bare() bool { return r.bare }

// PublicRefs reads refs inside the published namespaces and resolves HEAD to a
// published branch, matching gitx.Repo.PublicRefs.
func (r *Repository) PublicRefs(ctx context.Context) (*gitops.RefSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := publicRefs(r.repo.Storer)
	if err != nil {
		return nil, err
	}
	if len(current) == 0 {
		return nil, ErrEmptyRepository
	}
	set := &gitops.RefSet{Refs: current}
	set.Head, set.OID = resolveHead(r.repo.Storer, current)
	return set, nil
}

// Open discovers the repository containing path and rejects unsupported
// configurations.
func (b *Backend) Open(ctx context.Context, path string) (gitops.Repo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		path = "."
	}
	opened, err := Open(path)
	if err != nil {
		return nil, fmt.Errorf("open repository at %s: %w", path, err)
	}
	gitDir, _, found := findRepo(path)
	if !found {
		return nil, fmt.Errorf("open repository at %s: no git directory found", path)
	}
	return &Repository{gitDir: gitDir, bare: isBareLayout(gitDir), repo: opened.repo}, nil
}

// openRepository opens repoDir as a repository, refusing the shapes got cannot
// serve before any object is decoded.
func openRepository(repoDir string) (*git.Repository, error) {
	if err := refuseUnsupported(repoDir); err != nil {
		return nil, err
	}
	repo, err := git.PlainOpenWithOptions(repoDir, &git.PlainOpenOptions{DetectDotGit: false})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", repoDir, err)
	}
	return repo, nil
}

// InitMirror creates an empty bare mirror suitable for installing chunk packs.
// The repository config mirrors what gitx sets: no ref logs, no auto gc — a
// mirror is an artifact staging area, not a working repository.
func (b *Backend) InitMirror(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create mirror directory %s: %w", dir, err)
	}
	repo, err := git.PlainInit(dir, true)
	if err != nil {
		return fmt.Errorf("init bare mirror: %w", err)
	}
	cfg, err := repo.Config()
	if err != nil {
		return fmt.Errorf("read mirror config: %w", err)
	}
	cfg.Raw.Section("core").SetOption("logAllRefUpdates", "false")
	cfg.Raw.Section("gc").SetOption("auto", "0")
	if err := repo.SetConfig(cfg); err != nil {
		return fmt.Errorf("write mirror config: %w", err)
	}
	return nil
}

// CurrentRefs lists published refs in repoDir.
func (b *Backend) CurrentRefs(ctx context.Context, repoDir string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return nil, err
	}
	return publicRefs(repo.Storer)
}

// IsAncestor reports whether ancestor is contained in descendant's history.
// It is the go-git counterpart of `git merge-base --is-ancestor`: used by the
// publish pipeline to tell a fast-forward ref move from a rewritten one.
func (b *Backend) IsAncestor(ctx context.Context, repoDir, ancestor, descendant string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	repo, err := openRepository(repoDir)
	if err != nil {
		return false, err
	}
	ancestorHash, err := resolveCommit(repo.Storer, ancestor)
	if err != nil {
		return false, fmt.Errorf("resolve %s in %s: %w", ancestor, repoDir, err)
	}
	descendantHash, err := resolveCommit(repo.Storer, descendant)
	if err != nil {
		return false, fmt.Errorf("resolve %s in %s: %w", descendant, repoDir, err)
	}
	ancestorCommit, err := object.GetCommit(repo.Storer, ancestorHash)
	if err != nil {
		return false, fmt.Errorf("read %s in %s: %w", ancestor, repoDir, err)
	}
	descendantCommit, err := object.GetCommit(repo.Storer, descendantHash)
	if err != nil {
		return false, fmt.Errorf("read %s in %s: %w", descendant, repoDir, err)
	}
	return ancestorCommit.IsAncestor(descendantCommit)
}

// ReconcileRefs makes the mirror's published refs exactly match want and points
// HEAD at headRef.
func (b *Backend) ReconcileRefs(ctx context.Context, mirrorDir, headRef string, want map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(want) == 0 {
		return fmt.Errorf("reconcile refs: empty ref set")
	}
	if err := ValidateRefName(headRef); err != nil {
		return err
	}
	repo, err := openRepository(mirrorDir)
	if err != nil {
		return err
	}
	if err := validateWanted(want); err != nil {
		return err
	}
	current, err := publicRefs(repo.Storer)
	if err != nil {
		return err
	}
	if err := setWantedRefs(repo.Storer, mirrorDir, want); err != nil {
		return err
	}
	if err := deleteStaleRefs(repo.Storer, mirrorDir, current, want); err != nil {
		return err
	}
	head := plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.ReferenceName(headRef))
	if err := repo.Storer.SetReference(head); err != nil {
		return fmt.Errorf("set mirror HEAD to %s: %w", headRef, err)
	}
	return nil
}

// validateWanted rejects an object id or ref name before anything is written, so
// a bad entry cannot leave the mirror half-reconciled.
func validateWanted(want map[string]string) error {
	for name, oid := range want {
		if !refs.ValidOID(oid) {
			return fmt.Errorf("reconcile refs: ref %q has invalid object id %q", name, oid)
		}
		if err := ValidateRefName(name); err != nil {
			return err
		}
	}
	return nil
}

// setWantedRefs writes every wanted ref, in sorted order for reproducibility.
func setWantedRefs(st storer.Storer, mirrorDir string, want map[string]string) error {
	for _, name := range sortedNames(want) {
		ref := plumbing.NewHashReference(plumbing.ReferenceName(name), plumbing.NewHash(want[name]))
		if err := st.SetReference(ref); err != nil {
			return fmt.Errorf("set %s in %s: %w", name, mirrorDir, err)
		}
	}
	return nil
}

// deleteStaleRefs removes published refs the snapshot no longer lists.
func deleteStaleRefs(st storer.Storer, mirrorDir string, current, want map[string]string) error {
	for _, name := range sortedNames(current) {
		if _, keep := want[name]; keep {
			continue
		}
		if err := st.RemoveReference(plumbing.ReferenceName(name)); err != nil {
			return fmt.Errorf("delete %s in %s: %w", name, mirrorDir, err)
		}
	}
	return nil
}

// ValidateRefName applies the allowlist and then the Git ref-name grammar, which
// go-git enforces without a `git` binary.
func ValidateRefName(name string) error {
	if !refs.IsPublic(name) {
		return fmt.Errorf("ref %q is outside the published namespaces", name)
	}
	if err := plumbing.ReferenceName(name).Validate(); err != nil {
		return fmt.Errorf("invalid ref name %q: %w", name, err)
	}
	return nil
}

// publicRefs collects refs inside the published namespaces, keyed by full name.
func publicRefs(st storer.Storer) (map[string]string, error) {
	iter, err := st.IterReferences()
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	defer iter.Close()
	current := make(map[string]string)
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() != plumbing.HashReference {
			return nil
		}
		name := ref.Name().String()
		if !refs.IsPublic(name) {
			return nil
		}
		current[name] = ref.Hash().String()
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	return current, nil
}

// resolveHead returns the symbolic HEAD when it points at a published branch,
// otherwise the lexicographically first branch, falling back to any published
// ref so a tag-only repository still gets a head.
func resolveHead(st storer.Storer, published map[string]string) (head, oid string) {
	if ref, err := st.Reference(plumbing.HEAD); err == nil && ref.Type() == plumbing.SymbolicReference {
		if target := ref.Target().String(); published[target] != "" {
			return target, published[target]
		}
	}
	name := firstRefName(published, refs.HeadsPrefix)
	if name == "" {
		name = firstRefName(published, "")
	}
	return name, published[name]
}

// firstRefName returns the lexicographically first ref name with the prefix.
func firstRefName(published map[string]string, prefix string) string {
	best := ""
	for name := range published {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if best == "" || name < best {
			best = name
		}
	}
	return best
}

// sortedNames returns the map keys in sorted order.
func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
