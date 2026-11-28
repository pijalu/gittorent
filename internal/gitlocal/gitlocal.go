// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gitlocal is the go-git backend for local repository operations.
//
// Boundary (plan.md §3.4, normative): go-git owns everything that reads or
// writes a local repository — init, object and ref reading, the index, the
// worktree, commit/branch/tag bookkeeping, status, log, diff, remote
// bookkeeping. Canonical Git, reached through internal/gitx, keeps the
// operations whose output is published or verified: pack assembly
// (pack-objects), pack indexing (index-pack), integrity checking (fsck), and
// the wire protocol (upload-pack). Those four produce or consume the exact
// bytes a snapshot signs, so they stay on the reference implementation even
// where go-git could answer, and nothing here may re-implement them.
//
// Interop is a requirement, not a side effect: a repository this package writes
// must be usable by canonical git without repair, and a repository canonical git
// writes (including one materialised from verified got chunks) must be readable
// here. Both directions are covered by tests in this package, operation by
// operation.
package gitlocal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

// Repo is a handle on a local repository.
type Repo struct {
	repo *git.Repository
	path string
}

// InitOptions controls repository creation.
type InitOptions struct {
	// Bare creates a repository without a worktree.
	Bare bool
	// DefaultBranch is the branch HEAD points at before the first commit, e.g.
	// "main". Empty keeps the backend default.
	DefaultBranch string
}

// Init creates a repository at path, bare or with a worktree, and returns a
// handle on it. It fails when path already holds a repository.
func Init(path string, opts InitOptions) (*Repo, error) {
	var initOpts []git.InitOption
	if opts.DefaultBranch != "" {
		ref := plumbing.NewBranchReferenceName(opts.DefaultBranch)
		if err := ref.Validate(); err != nil {
			return nil, fmt.Errorf("init %s with default branch %q: %w", path, opts.DefaultBranch, err)
		}
		initOpts = append(initOpts, git.WithDefaultBranch(ref))
	}
	repo, err := git.PlainInit(path, opts.Bare, initOpts...)
	if err != nil {
		return nil, fmt.Errorf("init %s: %w", path, err)
	}
	return &Repo{repo: repo, path: path}, nil
}

// ErrNotARepository reports a path that holds no Git repository.
var ErrNotARepository = git.ErrRepositoryNotExists

// CreateIfMissing opens the repository at path, creating one when path holds
// none. It lets one command serve a fresh directory and an existing checkout.
func CreateIfMissing(path string, opts InitOptions) (*Repo, error) {
	repo, err := Open(path)
	if err == nil {
		return repo, nil
	}
	if !errors.Is(err, ErrNotARepository) {
		return nil, err
	}
	return Init(path, opts)
}

// Open opens the repository at path, bare or with a worktree.
func Open(path string) (*Repo, error) {
	repo, err := git.PlainOpen(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Repo{repo: repo, path: path}, nil
}

// Path returns the directory the repository was opened or created at.
func (r *Repo) Path() string { return r.path }

// Bare reports whether the repository has no worktree.
func (r *Repo) Bare() bool { return r.bare() }

// Head returns the symbolic target and the resolved commit ID of HEAD, e.g.
// ("refs/heads/main", "9f2c…"). An empty commit ID means HEAD is unborn.
func (r *Repo) Head() (ref string, commit string, err error) {
	h, err := r.repo.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read HEAD of %s: %w", r.path, err)
	}
	return h.Name().String(), h.Hash().String(), nil
}

// Status reports what the worktree and index differ from HEAD in, as sorted
// `git status --porcelain` style two-letter codes followed by the path. An empty
// result means the worktree is clean. A bare repository has no worktree and
// nothing to report, so it returns no entries and no error.
func (r *Repo) Status() ([]string, error) {
	if r.bare() {
		return nil, nil
	}
	wt, err := r.worktree()
	if err != nil {
		return nil, err
	}
	st, err := wt.Status()
	if err != nil {
		return nil, fmt.Errorf("status of %s: %w", r.path, err)
	}
	paths := make([]string, 0, len(st))
	for path := range st {
		paths = append(paths, path)
	}
	// Canonical git sorts by path, not by status code, so sort by path here too:
	// the two notations have to line up entry for entry to be comparable.
	sort.Strings(paths)
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		fileStatus := st[path]
		out = append(out, string(fileStatus.Staging)+string(fileStatus.Worktree)+" "+path)
	}
	return out, nil
}

// SetIdentity writes the user.name and user.email the next commit will be
// attributed to, the same two keys `git config user.name` writes.
func (r *Repo) SetIdentity(name, email string) error {
	if name == "" || email == "" {
		return fmt.Errorf("identity of %s needs a non-empty name and email", r.path)
	}
	cfg, err := r.repo.Config()
	if err != nil {
		return fmt.Errorf("read config of %s: %w", r.path, err)
	}
	cfg.User.Name = name
	cfg.User.Email = email
	if err := r.repo.SetConfig(cfg); err != nil {
		return fmt.Errorf("write config of %s: %w", r.path, err)
	}
	return nil
}

// worktree returns the worktree of a repository that has one, and refuses a
// bare repository loudly: every caller here needs files on disk.
func (r *Repo) worktree() (*git.Worktree, error) {
	wt, err := r.repo.Worktree()
	if errors.Is(err, git.ErrIsBareRepository) {
		return nil, fmt.Errorf("%s is bare: the operation needs a worktree", r.path)
	}
	if err != nil {
		return nil, fmt.Errorf("worktree of %s: %w", r.path, err)
	}
	return wt, nil
}

// exists reports whether path exists in the worktree.
func (r *Repo) exists(path string) bool {
	_, err := os.Lstat(filepath.Join(r.path, filepath.FromSlash(path)))
	return err == nil
}

func (r *Repo) bare() bool {
	_, err := r.repo.Worktree()
	return errors.Is(err, git.ErrIsBareRepository)
}
