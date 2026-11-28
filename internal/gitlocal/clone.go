// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
)

// CloneOptions controls a clone from a local repository.
type CloneOptions struct {
	// Bare clones without a worktree.
	Bare bool
	// Branch checks out this branch instead of the source's HEAD.
	Branch string
	// RemoteName names the created remote. Empty means "origin", as git does.
	RemoteName string
}

// Clone copies the local repository at url into dir, leaving a normal worktree and
// a remote named after RemoteName configured the way `git clone` configures it.
//
// Only local paths are cloned here. Cloning a verified snapshot goes through
// internal/fetch and the remote helper, so a URL that carries a scheme is refused
// rather than guessed at.
func Clone(url, dir string, opts CloneOptions) (*Repo, error) {
	if err := requireLocalRepository(url); err != nil {
		return nil, err
	}
	cloneOpts := &git.CloneOptions{URL: url, RemoteName: remoteName(opts.RemoteName), Bare: opts.Bare}
	if opts.Branch != "" {
		cloneOpts.ReferenceName = plumbing.NewBranchReferenceName(opts.Branch)
		cloneOpts.SingleBranch = false
	}
	if _, err := git.PlainCloneContext(context.Background(), dir, cloneOpts); err != nil {
		return nil, fmt.Errorf("clone %s into %s: %w", url, dir, err)
	}
	// Reopen through the same path every other operation takes, so discovery,
	// guards and the resolved root are one code path, not two.
	return Open(dir)
}

// remoteName is the remote a clone configures: explicit, else git's default.
func remoteName(configured string) string {
	if configured != "" {
		return configured
	}
	return "origin"
}

// requireLocalRepository refuses anything that is not an existing local
// repository: a scheme means the caller wanted a network clone, which is not this
// function, and a missing path is a typo worth naming.
func requireLocalRepository(url string) error {
	if strings.Contains(url, "://") || strings.HasPrefix(url, "git@") || strings.HasPrefix(url, "got::") {
		return fmt.Errorf("clone %q: this clones local repositories only; a verified snapshot is cloned with 'got clone'", url)
	}
	info, err := os.Stat(url)
	if err != nil {
		return fmt.Errorf("clone %q: %w", url, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("clone %q: not a directory", url)
	}
	if _, _, found := findRepo(url); !found {
		return fmt.Errorf("clone %q: no repository there; pass the path of one that exists", url)
	}
	return nil
}
