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

// localUsage documents the local Git commands. They are thin: the work happens
// in internal/gitlocal, and the real CLI surface with its output formats lands in
// G13 — this is what makes the backend reachable and testable from the outside.
const localUsage = `  got add      [--repo PATH] [--] PATH...         stage changes (all of them by default)
  got status   [--repo PATH]                      report what differs from HEAD
  got commit   -m MESSAGE [--repo PATH] [-a]      record the staged tree
               [--allow-empty] [--author "N <E>"]
  got log      [--repo PATH] [-n N] [--oneline]   print history, newest first
  got diff     [--repo PATH] [FROM] [TO]          unified diff between two revisions
  got branch   [--repo PATH] [-d] [NAME]          list, create or delete a branch
  got checkout [--repo PATH] [-b] [-f] NAME       switch the worktree and HEAD
  got tag      [--repo PATH] [-m MESSAGE] [NAME]  list, create or delete a tag
  got remote   [--repo PATH] [add NAME URL]       list, add or remove a remote
               [--repo PATH] [remove NAME]
`

// localCommand is one of the go-git-backed commands, dispatched in run.
var localCommands = map[string]func([]string) error{
	"add":      runAdd,
	"status":   runStatus,
	"commit":   runCommit,
	"log":      runLog,
	"diff":     runDiff,
	"branch":   runBranch,
	"checkout": runCheckout,
	"tag":      runTag,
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
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	var repoPath string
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
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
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
	fs := flag.NewFlagSet("commit", flag.ContinueOnError)
	var repoPath string
	message := fs.String("m", "", "commit message")
	all := fs.Bool("a", false, "stage tracked changes first")
	allowEmpty := fs.Bool("allow-empty", false, "record a commit that changes nothing")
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
	hash, err := repo.Commit(*message, gitlocal.CommitOptions{All: *all, AllowEmpty: *allowEmpty, Author: sig})
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, hash)
	return nil
}

func runLog(args []string) error {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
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
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	var repoPath string
	if err := localFlags(fs, args, &repoPath); err != nil {
		return err
	}
	repo, err := openLocal(repoPath)
	if err != nil {
		return err
	}
	revs := fs.Args()
	for len(revs) < 2 {
		revs = append(revs, "")
	}
	patch, err := repo.Diff(revs[0], revs[1])
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, patch)
	return nil
}

func runBranch(args []string) error {
	fs := flag.NewFlagSet("branch", flag.ContinueOnError)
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
	fs := flag.NewFlagSet("checkout", flag.ContinueOnError)
	var repoPath string
	create := fs.Bool("b", false, "create the branch first")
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
	return repo.Checkout(gitlocal.CheckoutOptions{
		Branch: target,
		Create: *create,
		Force:  *force,
	})
}

func runTag(args []string) error {
	fs := flag.NewFlagSet("tag", flag.ContinueOnError)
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
	fs := flag.NewFlagSet("remote", flag.ContinueOnError)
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
