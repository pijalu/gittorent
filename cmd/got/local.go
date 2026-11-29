// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/gitlocal"
)

// localUsage documents the local Git commands. They are thin: the work happens in
// internal/gitlocal, and `got help COMMAND` carries the detail.
const localUsage = `  got add      [--repo PATH] [--] PATH...         stage changes (all of them by default)
  got status   [--repo PATH]                      report what differs from HEAD
  got commit   -m MESSAGE [--repo PATH] [-a]      record the staged tree
               [--amend] [--allow-empty] [--author "N <E>"]
  got log      [--repo PATH] [-n N] [--oneline]   print history, newest first
  got diff     [--repo PATH] [--cached] [FROM TO] unstaged by default, staged with
                                                  --cached, or between two revisions
  got show     [--repo PATH] [REV]                print one commit and its patch
  got branch   [--repo PATH] [-d] [NAME]          list, create or delete a branch
  got checkout [--repo PATH] [-b|-c] [-f] NAME    switch the worktree and HEAD
  got switch   [--repo PATH] [-c] [-f] NAME       same, spelled the newer way
  got tag      [--repo PATH] [-m MESSAGE] [NAME]  list, create or delete a tag
  got merge    [--repo PATH] REF                  merge a ref: fast-forward when possible,
                [--merge]                           else a three-way merge commit; conflicts
                                                    and unrelated histories are refused
  got rebase   [--repo PATH] [UPSTREAM]           replay this branch onto UPSTREAM
                (default refs/remotes/origin/<branch>, recorded by got pull)
  got remote   [--repo PATH] [add NAME URL]       list, add or remove a remote
               [--repo PATH] [remove NAME]
`

// localCommands are the go-git-backed commands, dispatched in run.
var localCommands = map[string]func([]string) error{
	"add":      runAdd,
	"status":   runStatus,
	"commit":   runCommit,
	"log":      runLog,
	"diff":     runDiff,
	"show":     runShow,
	"branch":   runBranch,
	"checkout": runCheckout,
	"switch":   runCheckout,
	"tag":      runTag,
	"merge":    runMerge,
	"rebase":   runRebase,
	"remote":   runRemote,
}

// runLocal dispatches a local Git command, or rejects an unknown one.
func runLocal(command string, args []string) error {
	handler, ok := localCommands[command]
	if !ok {
		return fmt.Errorf("unknown command %q", command)
	}
	return handler(args)
}

// localFlags parses args into fs, moving flags ahead of positionals the way
// got's other commands do, and returns the parsed repository path.
func localFlags(fs *flag.FlagSet, args []string, repo *string) error {
	fs.StringVar(repo, "repo", ".", "path inside the repository")
	return fs.Parse(flagsBeforeArgs(fs, args))
}

// openLocal opens the repository the command was pointed at.
func openLocal(path string) (*gitlocal.Repo, error) {
	repo, err := gitlocal.Open(path)
	if err != nil {
		return nil, err
	}
	return repo, nil
}

func runAdd(args []string) error {
	fs := newFlagSet("add")
	var repoPath string
	// -A and --all are accepted because `git add -A` is the form muscle memory
	// reaches for; staging everything is already the default, so they are spellings
	// of the same thing rather than a mode.
	all := fs.Bool("A", false, "stage every change (the default; same as --all)")
	fs.BoolVar(all, "all", false, "stage every change (the default; same as -A)")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	return repo.Add(fs.Args()...)
}

func runStatus(args []string) error {
	fs := newFlagSet("status")
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	changes, err := repo.Status()
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		fmt.Fprintln(os.Stdout, "nothing to commit, working tree clean")
		return nil
	}
	for _, change := range changes {
		fmt.Fprintln(os.Stdout, change)
	}
	return nil
}

func runCommit(args []string) error {
	fs := newFlagSet("commit")
	var repoPath string
	message := fs.String("m", "", "commit message")
	all := fs.Bool("a", false, "stage tracked changes first")
	allowEmpty := fs.Bool("allow-empty", false, "record a commit that changes nothing")
	amend := fs.Bool("amend", false, "replace the commit HEAD points at")
	author := fs.String("author", "", "identity to attribute the commit to, as \"Name <email>\"")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	sig, err := parseSignature(*author)
	if err != nil {
		return err
	}
	hash, err := repo.Commit(*message, gitlocal.CommitOptions{All: *all, AllowEmpty: *allowEmpty, Amend: *amend, Author: sig})
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, hash)
	return nil
}

func runLog(args []string) error {
	fs := newFlagSet("log")
	var repoPath string
	limit := fs.Int("n", 10, "number of commits to print")
	oneline := fs.Bool("oneline", false, "print one line per commit")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	commits, err := repo.Log(*limit)
	if err != nil {
		return err
	}
	printCommits(os.Stdout, commits, *oneline)
	return nil
}

// printCommits renders history the way `git log` and `git log --oneline` do.
func printCommits(w io.Writer, commits []gitlocal.Commit, oneline bool) {
	for _, commit := range commits {
		if oneline {
			fmt.Fprintf(w, "%s %s\n", shortHash(commit.Hash), subject(commit.Message))
			continue
		}
		fmt.Fprintf(w, "commit %s\nAuthor: %s\nDate:   %s\n\n", commit.Hash, commit.Author, commit.When.Format("2006-01-02 15:04:05 -0700"))
		for _, line := range strings.Split(commit.Message, "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
		fmt.Fprintln(w)
	}
}

func runDiff(args []string) error {
	fs := newFlagSet("diff")
	var repoPath string
	staged := fs.Bool("cached", false, "diff the index against HEAD, like git diff --cached")
	fs.BoolVar(staged, "staged", false, "same as --cached")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	patch, err := localPatch(repo, *staged, fs.Args())
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, patch)
	return nil
}

// localPatch picks the diff a user asked for by argument count: no revision is the
// worktree (or the index with --cached), one or two revisions are a revision diff.
func localPatch(repo *gitlocal.Repo, staged bool, revs []string) (string, error) {
	switch len(revs) {
	case 0:
		if staged {
			return repo.DiffStaged()
		}
		return repo.DiffWorktree()
	case 1:
		return repo.Diff(revs[0], "")
	case 2:
		return repo.Diff(revs[0], revs[1])
	default:
		return "", fmt.Errorf("diff takes at most two revisions, got %d", len(revs))
	}
}

func runShow(args []string) error {
	fs := newFlagSet("show")
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	out, err := repo.Show(fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, out)
	return nil
}

func runMerge(args []string) error {
	fs := newFlagSet("merge")
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	ref := fs.Arg(0)
	if ref == "" {
		return errors.New("merge needs the branch or commit to merge")
	}
	result, err := repo.Merge(ref)
	if err != nil {
		return err
	}
	switch {
	case result.UpToDate:
		fmt.Fprintln(os.Stdout, "Already up to date.")
	case result.FastForward:
		fmt.Fprintf(os.Stdout, "fast-forwarded to %s\n", ref)
	default:
		fmt.Fprintf(os.Stdout, "merged %s as %s\n", ref, shortCommit(result.To))
	}
	return nil
}

func runBranch(args []string) error {
	fs := newFlagSet("branch")
	var repoPath string
	remove := fs.Bool("d", false, "delete the named branch")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	name := fs.Arg(0)
	switch {
	case name == "":
		branches, err := repo.Branches()
		if err != nil {
			return err
		}
		for _, branch := range branches {
			marker := "  "
			if branch.Current {
				marker = "* "
			}
			fmt.Fprintf(os.Stdout, "%s%s %s\n", marker, branch.Name, shortHash(branch.Commit))
		}
		return nil
	case *remove:
		return repo.DeleteBranch(name)
	default:
		return repo.CreateBranch(name)
	}
}

func runCheckout(args []string) error {
	fs := newFlagSet("checkout")
	var repoPath string
	create := fs.Bool("b", false, "create the branch first")
	fs.BoolVar(create, "c", false, "same as -b, the spelling `git switch` uses")
	force := fs.Bool("f", false, "discard local changes")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	target := fs.Arg(0)
	if target == "" {
		return errors.New("checkout needs a branch or commit")
	}
	return repo.Checkout(checkoutOptions(repo, target, *create, *force))
}

// checkoutOptions picks the one thing `git checkout` was asked for: a branch when
// one by that name exists (or is being created), otherwise a revision, which is
// how `got checkout <sha>` detaches HEAD. The engine takes a branch and a commit as
// mutually exclusive, so exactly one is set here.
func checkoutOptions(repo *gitlocal.Repo, target string, create, force bool) gitlocal.CheckoutOptions {
	opts := gitlocal.CheckoutOptions{Branch: target, Create: create, Force: force}
	if !create && !branchExists(repo, target) {
		opts.Branch = ""
		opts.Commit = target
	}
	return opts
}

// branchExists reports whether a local branch of that name exists.
func branchExists(repo *gitlocal.Repo, name string) bool {
	branches, err := repo.Branches()
	if err != nil {
		return false
	}
	for _, branch := range branches {
		if branch.Name == name {
			return true
		}
	}
	return false
}

func runTag(args []string) error {
	fs := newFlagSet("tag")
	var repoPath string
	message := fs.String("m", "", "annotate the tag with this message")
	remove := fs.Bool("d", false, "delete the named tag")
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	name := fs.Arg(0)
	switch {
	case name == "":
		tags, err := repo.Tags()
		if err != nil {
			return err
		}
		for _, tag := range tags {
			if tag.Annotated {
				fmt.Fprintf(os.Stdout, "%s %s\n", tag.Name, subject(tag.Message))
				continue
			}
			fmt.Fprintln(os.Stdout, tag.Name)
		}
		return nil
	case *remove:
		return repo.DeleteTag(name)
	default:
		return repo.CreateTag(name, *message)
	}
}

func runRemote(args []string) error {
	fs := newFlagSet("remote")
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return printRemotes(repo)
	}
	switch rest[0] {
	case "add":
		if len(rest) != 3 {
			return errors.New("remote add needs a name and a URL")
		}
		return repo.AddRemote(rest[1], rest[2])
	case "remove", "rm":
		if len(rest) != 2 {
			return errors.New("remote remove needs a name")
		}
		return repo.RemoveRemote(rest[1])
	default:
		return fmt.Errorf("unknown remote subcommand %q: use add or remove", rest[0])
	}
}

func printRemotes(repo *gitlocal.Repo) error {
	remotes, err := repo.Remotes()
	if err != nil {
		return err
	}
	for _, remote := range remotes {
		for _, url := range remote.URLs {
			fmt.Fprintf(os.Stdout, "%s\t%s\n", remote.Name, url)
		}
	}
	return nil
}

// parseSignature turns "Name <email>" into an identity, or nil when the argument
// is empty.
func parseSignature(value string) (*gitlocal.Signature, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	open := strings.LastIndex(value, "<")
	closeAt := strings.LastIndex(value, ">")
	if open < 0 || closeAt < open {
		return nil, fmt.Errorf("identity %q is not \"Name <email>\"", value)
	}
	return &gitlocal.Signature{
		Name:  strings.TrimSpace(value[:open]),
		Email: strings.TrimSpace(value[open+1 : closeAt]),
	}, nil
}

// shortHash abbreviates a commit ID the way git does by default.
func shortHash(hash string) string {
	if len(hash) <= 7 {
		return hash
	}
	return hash[:7]
}

// subject is the first line of a message.
func subject(message string) string {
	if line, _, found := strings.Cut(message, "\n"); found {
		return line
	}
	return message
}
