// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

// Branch is one local branch and the commit it points at.
type Branch struct {
	Name    string
	Commit  string
	Current bool
}

// Tag is one tag with the commit it resolves to. Annotated reports whether the
// tag is a tag object rather than a bare ref.
type Tag struct {
	Name      string
	Commit    string
	Annotated bool
	Message   string
}

// CheckoutOptions selects what Checkout switches to. Exactly one of Branch and
// Commit is used; Create with Branch starts a new branch at HEAD, like
// `git checkout -b`.
type CheckoutOptions struct {
	Branch string
	Commit string
	Create bool
	Force  bool
}

// CurrentBranch returns the short name of the branch HEAD points at, or "" when
// HEAD is detached. The name is reported for an unborn HEAD too, which is how
// `git rev-parse --abbrev-ref HEAD` behaves after `git init`.
func (r *Repo) CurrentBranch() (string, error) {
	ref, err := r.repo.Reference(plumbing.HEAD, false)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read HEAD of %s: %w", r.path, err)
	}
	if ref.Type() != plumbing.SymbolicReference {
		return "", nil
	}
	return shortBranch(string(ref.Target())), nil
}

// BranchCommit returns the commit a local branch points at, as a hex id. It is what
// an update compares against: the branch is either already at the snapshot's commit
// or it is behind it.
func (r *Repo) BranchCommit(name string) (string, error) {
	ref, err := r.repo.Reference(plumbing.NewBranchReferenceName(name), false)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", fmt.Errorf("branch %q does not exist in %s", name, r.path)
	}
	if err != nil {
		return "", fmt.Errorf("read branch %q of %s: %w", name, r.path, err)
	}
	return ref.Hash().String(), nil
}

// ResolveCommit resolves any revision expression — branch, tag, remote-tracking
// ref, full or abbreviated hash, HEAD~n — to the commit it names, as a hex id.
// BranchCommit only names local branches; this is the general read side.
func (r *Repo) ResolveCommit(rev string) (string, error) {
	c, err := r.commit(rev)
	if err != nil {
		return "", err
	}
	return c.Hash.String(), nil
}

// Branches lists the local branches, sorted by name.
func (r *Repo) Branches() ([]Branch, error) {
	current, err := r.CurrentBranch()
	if err != nil {
		return nil, err
	}
	iter, err := r.repo.Branches()
	if err != nil {
		return nil, fmt.Errorf("branches of %s: %w", r.path, err)
	}
	defer iter.Close()

	var out []Branch
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		name := shortBranch(ref.Name().String())
		out = append(out, Branch{Name: name, Commit: ref.Hash().String(), Current: name == current})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("branches of %s: %w", r.path, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// CreateBranch points a new branch at the current HEAD, the way
// `git branch <name>` does. It refuses to move an existing branch.
func (r *Repo) CreateBranch(name string) error {
	ref := plumbing.NewBranchReferenceName(name)
	if err := plumbing.ValidateBranchName(name); err != nil {
		return fmt.Errorf("create branch %q in %s: %w", name, r.path, err)
	}
	head, err := r.resolveRev("HEAD")
	if err != nil {
		return err
	}
	if _, err := r.repo.Storer.Reference(ref); err == nil {
		return fmt.Errorf("create branch %q in %s: branch already exists", name, r.path)
	} else if !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return fmt.Errorf("create branch %q in %s: %w", name, r.path, err)
	}
	if err := r.repo.Storer.SetReference(plumbing.NewHashReference(ref, head)); err != nil {
		return fmt.Errorf("create branch %q in %s: %w", name, r.path, err)
	}
	return nil
}

// DeleteBranch removes a branch ref. It refuses to delete the branch HEAD points
// at, and does not pretend a missing branch existed.
func (r *Repo) DeleteBranch(name string) error {
	ref := plumbing.NewBranchReferenceName(name)
	if current, err := r.CurrentBranch(); err == nil && current == shortBranch(ref.String()) {
		return fmt.Errorf("delete branch %q in %s: it is the current branch", name, r.path)
	}
	if _, err := r.repo.Storer.Reference(ref); errors.Is(err, plumbing.ErrReferenceNotFound) {
		return fmt.Errorf("delete branch %q in %s: branch not found", name, r.path)
	} else if err != nil {
		return fmt.Errorf("delete branch %q in %s: %w", name, r.path, err)
	}
	if err := r.repo.Storer.RemoveReference(ref); err != nil {
		return fmt.Errorf("delete branch %q in %s: %w", name, r.path, err)
	}
	// `git branch -d` also drops the branch's config section; go-git keeps it in
	// its own config store, so remove it there when present.
	if err := r.repo.DeleteBranch(name); err != nil && !errors.Is(err, git.ErrBranchNotFound) {
		return fmt.Errorf("delete branch %q config in %s: %w", name, r.path, err)
	}
	return nil
}

// Checkout switches the worktree and HEAD to a branch or commit.
func (r *Repo) Checkout(opts CheckoutOptions) error {
	wt, err := r.worktree()
	if err != nil {
		return err
	}
	co := &git.CheckoutOptions{Create: opts.Create, Force: opts.Force}
	switch {
	case opts.Branch != "" && opts.Commit != "":
		return fmt.Errorf("checkout in %s: branch and commit are mutually exclusive", r.path)
	case opts.Branch != "":
		if err := plumbing.ValidateBranchName(opts.Branch); err != nil {
			return fmt.Errorf("checkout %q in %s: %w", opts.Branch, r.path, err)
		}
		co.Branch = plumbing.NewBranchReferenceName(opts.Branch)
	case opts.Commit != "":
		hash, err := r.resolveRev(opts.Commit)
		if err != nil {
			return err
		}
		co.Hash = hash
	default:
		return fmt.Errorf("checkout in %s: a branch or commit is required", r.path)
	}
	if err := wt.Checkout(co); err != nil {
		return fmt.Errorf("checkout %q in %s: %w", opts.Branch+opts.Commit, r.path, err)
	}
	return nil
}

// EnsureBranch checks out Branch, creating it at HEAD when it does not exist
// yet. It is what `got init` needs after creating a repository: a known starting
// point that canonical git agrees with.
func (r *Repo) EnsureBranch(name string) error {
	if _, err := r.repo.Storer.Reference(plumbing.NewBranchReferenceName(name)); err == nil {
		return r.Checkout(CheckoutOptions{Branch: name})
	}
	return r.Checkout(CheckoutOptions{Branch: name, Create: true})
}

// CreateTag tags HEAD. A non-empty message creates an annotated tag object, an
// empty one a lightweight ref, matching `git tag` and `git tag -a -m`.
func (r *Repo) CreateTag(name, message string) error {
	head, err := r.resolveRev("HEAD")
	if err != nil {
		return err
	}
	var opts *git.CreateTagOptions
	if strings.TrimSpace(message) != "" {
		sig, err := r.signature(nil, time.Time{})
		if err != nil {
			return err
		}
		opts = &git.CreateTagOptions{Tagger: sig, Message: message}
	}
	if _, err := r.repo.CreateTag(name, head, opts); err != nil {
		return fmt.Errorf("create tag %q in %s: %w", name, r.path, err)
	}
	return nil
}

// DeleteTag removes a tag ref.
func (r *Repo) DeleteTag(name string) error {
	if _, err := r.repo.Storer.Reference(plumbing.NewTagReferenceName(name)); errors.Is(err, plumbing.ErrReferenceNotFound) {
		return fmt.Errorf("delete tag %q in %s: tag not found", name, r.path)
	}
	if err := r.repo.DeleteTag(name); err != nil {
		return fmt.Errorf("delete tag %q in %s: %w", name, r.path, err)
	}
	return nil
}

// Tags lists the tags, sorted by name, resolving annotated tags to their commit.
func (r *Repo) Tags() ([]Tag, error) {
	iter, err := r.repo.Tags()
	if err != nil {
		return nil, fmt.Errorf("tags of %s: %w", r.path, err)
	}
	defer iter.Close()

	var out []Tag
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		tag := Tag{Name: strings.TrimPrefix(ref.Name().String(), "refs/tags/")}
		if obj, err := r.repo.TagObject(ref.Hash()); err == nil {
			tag.Annotated = true
			tag.Message = strings.TrimRight(obj.Message, "\n")
			if commit, err := obj.Commit(); err == nil {
				tag.Commit = commit.Hash.String()
			}
		} else {
			tag.Commit = ref.Hash().String()
		}
		out = append(out, tag)
		return nil
	})
	if err != nil && !errors.Is(err, storer.ErrStop) {
		return nil, fmt.Errorf("tags of %s: %w", r.path, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// shortBranch turns refs/heads/main into main.
func shortBranch(ref string) string {
	return strings.TrimPrefix(ref, "refs/heads/")
}
