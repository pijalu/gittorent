// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestLocalCommandsDriveARealRepository walks the local Git vocabulary the way a
// user would — init, add, commit, log, status, diff, branch, checkout, tag,
// remote — and then hands the same repository to canonical git. The assertions are
// canonical git's: fsck --strict, rev-parse, status --porcelain.
func TestLocalCommandsDriveARealRepository(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	requireRun(t, "init", "--branch", "main", "--user", "got test <test@example.com>")
	if got := strings.TrimSpace(gittest.Git(t, dir, "symbolic-ref", "--short", "HEAD")); got != "main" {
		t.Fatalf("git HEAD branch = %q, want main", got)
	}

	writeFile(t, dir, "README.md", "# local\n")
	requireRun(t, "add", "README.md")
	requireRun(t, "commit", "-m", "initial commit")
	requireRun(t, "status")
	requireRun(t, "log", "--oneline")

	if got := strings.TrimSpace(gittest.Git(t, dir, "log", "-1", "--pretty=%s")); got != "initial commit" {
		t.Fatalf("git log subject = %q", got)
	}
	requireCleanInGit(t, dir)

	// diff: change a file and read the change back as a patch canonical git applies.
	writeFile(t, dir, "README.md", "# local\nmore\n")
	requireRun(t, "add")
	requireRun(t, "commit", "-m", "second commit")
	if patch := captureRun(t, "diff", "HEAD~1", "HEAD"); !strings.Contains(patch, "+more") {
		t.Fatalf("got diff HEAD~1 HEAD = %q, want the added line", patch)
	}

	requireRun(t, "branch")
	requireRun(t, "branch", "topic")
	requireRun(t, "checkout", "topic")
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != "topic" {
		t.Fatalf("git HEAD branch = %q, want topic", got)
	}
	requireRun(t, "checkout", "main")
	gittest.Git(t, dir, "branch", "-D", "topic")

	requireRun(t, "tag", "-m", "release one", "v1")
	if got := strings.TrimSpace(gittest.Git(t, dir, "cat-file", "-t", "v1")); got != "tag" {
		t.Fatalf("git cat-file -t v1 = %q, want an annotated tag", got)
	}

	requireRun(t, "remote", "add", "origin", "https://example.invalid/repo.git")
	if got := strings.TrimSpace(gittest.Git(t, dir, "config", "--get", "remote.origin.url")); got != "https://example.invalid/repo.git" {
		t.Fatalf("git remote.origin.url = %q", got)
	}
	requireRun(t, "remote")

	gittest.Git(t, dir, "fsck", "--strict")
}

// TestLocalStatusReportsCleanWorktree pins the wording a user sees when there is
// nothing to report: silence would look like a failure.
func TestLocalStatusReportsCleanWorktree(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	requireRun(t, "init", "--branch", "main", "--user", "got test <test@example.com>")
	writeFile(t, dir, "a.txt", "one\n")
	requireRun(t, "add", "a.txt")
	requireRun(t, "commit", "-m", "initial commit")

	if out := captureRun(t, "status"); !strings.Contains(out, "working tree clean") {
		t.Fatalf("got status = %q, want the clean-worktree message", out)
	}
}

// TestLocalCommandsRefuseUninitialisedRepo keeps the failure a user can act on:
// no repository here, run got init.
func TestLocalCommandsRefuseUninitialisedRepo(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	err := run([]string{"status"})
	if err == nil {
		t.Fatal("status succeeded outside a repository")
	}
	if !strings.Contains(err.Error(), "repository") {
		t.Fatalf("error = %v, want it to name the missing repository", err)
	}
}

// requireRun runs got with args, failing the test when it errors.
func requireRun(t *testing.T, args ...string) {
	t.Helper()
	if err := run(args); err != nil {
		t.Fatalf("got %s: %v", strings.Join(args, " "), err)
	}
}

// captureRun runs got with args and returns what it printed on stdout.
func captureRun(t *testing.T, args ...string) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatalf("temp file: %v", err)
	}
	defer file.Close()
	original := os.Stdout
	os.Stdout = file
	runErr := run(args)
	os.Stdout = original
	if runErr != nil {
		t.Fatalf("got %s: %v", strings.Join(args, " "), runErr)
	}
	out, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatalf("read captured output: %v", err)
	}
	return string(out)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func requireCleanInGit(t *testing.T, dir string) {
	t.Helper()
	if lines := strings.TrimSpace(gittest.Git(t, dir, "--no-optional-locks", "status", "--porcelain")); lines != "" {
		t.Fatalf("git status --porcelain = %q, want a clean worktree", lines)
	}
}
