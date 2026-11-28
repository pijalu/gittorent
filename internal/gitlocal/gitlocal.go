// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gitlocal is the go-git backend for local repository operations.
//
// Boundary (plan.md §3.4, normative): go-git owns everything that reads or
// writes a local repository — init, object and ref reading, the index, the
// worktree, commit/branch/tag bookkeeping. Canonical Git, reached through
// internal/gitx, keeps the operations whose output is published or verified:
// pack assembly (pack-objects), pack indexing (index-pack), integrity checking
// (fsck), and the wire protocol (upload-pack). Those four produce or consume the
// exact bytes a snapshot signs, so they stay on the reference implementation
// even where go-git could answer, and nothing here may re-implement them.
//
// Interop is a requirement, not a side effect: a repository this package writes
// must be usable by canonical git without repair, and a repository canonical git
// writes (including one materialised from verified got chunks) must be readable
// here. Both directions are covered by tests in this package.
package gitlocal

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

// Repo is a handle on a local repository.
type Repo struct {
	repo *git.Repository
	path string
}

// Init creates a repository at path, bare or with a worktree, and returns a
// handle on it. It fails when path already holds a repository.
func Init(path string, bare bool) (*Repo, error) {
	repo, err := git.PlainInit(path, bare)
	if err != nil {
		return nil, fmt.Errorf("init %s: %w", path, err)
	}
	return &Repo{repo: repo, path: path}, nil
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
	wt, err := r.repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("worktree of %s: %w", r.path, err)
	}
	st, err := wt.Status()
	if err != nil {
		return nil, fmt.Errorf("status of %s: %w", r.path, err)
	}
	out := make([]string, 0, len(st))
	for path, fileStatus := range st {
		out = append(out, string(fileStatus.Staging)+string(fileStatus.Worktree)+" "+path)
	}
	sort.Strings(out)
	return out, nil
}

// Commit is one entry of the history Log walks.
type Commit struct {
	Hash    string
	Message string
	When    time.Time
}

// Log returns up to limit commits reachable from HEAD, newest first. A limit of
// zero or less means the whole history.
func (r *Repo) Log(limit int) ([]Commit, error) {
	iter, err := r.repo.Log(&git.LogOptions{Order: git.LogOrderCommitterTime})
	if err != nil {
		return nil, fmt.Errorf("log of %s: %w", r.path, err)
	}
	defer iter.Close()

	var out []Commit
	err = iter.ForEach(func(c *object.Commit) error {
		if limit > 0 && len(out) >= limit {
			return storer.ErrStop
		}
		out = append(out, Commit{
			Hash:    c.Hash.String(),
			Message: strings.TrimRight(c.Message, "\n"),
			When:    c.Committer.When,
		})
		return nil
	})
	if err != nil && !errors.Is(err, storer.ErrStop) {
		return nil, fmt.Errorf("log of %s: %w", r.path, err)
	}
	return out, nil
}

func (r *Repo) bare() bool {
	_, err := r.repo.Worktree()
	return errors.Is(err, git.ErrIsBareRepository)
}
