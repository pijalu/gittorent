// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// Signature is the name and email a commit or tag is attributed to.
type Signature struct {
	Name  string
	Email string
}

// CommitOptions controls what a commit records.
type CommitOptions struct {
	// All stages every tracked change before committing, like `git commit -a`.
	All bool
	// AllowEmpty records a commit even when it changes no tree entry.
	AllowEmpty bool
	// Amend replaces the commit HEAD points at instead of adding one.
	Amend bool
	// Author overrides the configured identity. When nil the repository config,
	// then the GIT_AUTHOR_NAME/GIT_AUTHOR_EMAIL environment is used.
	Author *Signature
	// When overrides the commit timestamp. Zero means now.
	When time.Time
}

// Add stages the named paths, in the `git add` sense: a new or modified file is
// written to the index, and a path that no longer exists on disk is staged as a
// deletion. An empty list, "", or "." stages every change in the worktree, which
// is `git add -A`.
func (r *Repo) Add(paths ...string) error {
	wt, err := r.worktree()
	if err != nil {
		return err
	}
	if len(paths) == 0 || (len(paths) == 1 && (paths[0] == "." || paths[0] == "")) {
		if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
			return fmt.Errorf("add all in %s: %w", r.path, err)
		}
		return nil
	}
	for _, path := range paths {
		if err := r.addOne(wt, path); err != nil {
			return err
		}
	}
	return nil
}

// addOne stages a single path, staging a deletion when the path is gone.
func (r *Repo) addOne(wt *git.Worktree, path string) error {
	clean := filepath.ToSlash(filepath.Clean(path))
	if !r.exists(clean) {
		if _, err := wt.Remove(clean); err != nil {
			return fmt.Errorf("stage deletion of %s in %s: %w", clean, r.path, err)
		}
		return nil
	}
	if _, err := wt.Add(clean); err != nil {
		return fmt.Errorf("add %s in %s: %w", clean, r.path, err)
	}
	return nil
}

// Commit records the staged tree as a commit and returns its ID. The message is
// stored verbatim, minus surrounding blank lines, which is what canonical git
// does after its own cleanup.
func (r *Repo) Commit(message string, opts CommitOptions) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", fmt.Errorf("commit in %s: message must not be empty", r.path)
	}
	wt, err := r.worktree()
	if err != nil {
		return "", err
	}
	sig, err := r.signature(opts.Author, opts.When)
	if err != nil {
		return "", err
	}
	verb := commitVerb(opts.Amend)
	hash, err := wt.Commit(strings.TrimSpace(message)+"\n", &git.CommitOptions{
		All:               opts.All,
		AllowEmptyCommits: opts.AllowEmpty,
		Amend:             opts.Amend,
		Author:            sig,
		Committer:         sig,
	})
	if errors.Is(err, git.ErrEmptyCommit) {
		return "", fmt.Errorf("commit in %s: nothing staged to commit", r.path)
	}
	if err != nil {
		return "", fmt.Errorf("%s in %s: %w", verb, r.path, err)
	}
	return hash.String(), nil
}

// commitVerb names the operation in errors, so an amend failure does not read as
// a plain commit failure.
func commitVerb(amend bool) string {
	if amend {
		return "amend commit"
	}
	return "commit"
}

// signature resolves the identity a commit or tag is attributed to: the explicit
// override, then the repository config, then the environment. It refuses loudly
// rather than inventing an author, exactly as canonical git does.
func (r *Repo) signature(author *Signature, when time.Time) (*object.Signature, error) {
	name, email := r.identityOverride(author)
	if name == "" || email == "" {
		return nil, fmt.Errorf("no commit identity for %s: set user.name and user.email (got init writes them) or GIT_AUTHOR_NAME/GIT_AUTHOR_EMAIL", r.path)
	}
	if when.IsZero() {
		when = time.Now()
	}
	// Git stores whole seconds, so truncate here instead of round-tripping a
	// timestamp canonical git will not reproduce.
	return &object.Signature{Name: name, Email: email, When: when.Truncate(time.Second)}, nil
}

// identityOverride returns the first complete name/email pair it can find.
func (r *Repo) identityOverride(author *Signature) (string, string) {
	if author != nil && author.Name != "" && author.Email != "" {
		return author.Name, author.Email
	}
	if cfg, err := r.repo.Config(); err == nil && cfg.User.Name != "" && cfg.User.Email != "" {
		return cfg.User.Name, cfg.User.Email
	}
	return os.Getenv("GIT_AUTHOR_NAME"), os.Getenv("GIT_AUTHOR_EMAIL")
}
