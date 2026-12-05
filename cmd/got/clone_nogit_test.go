// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/got/internal/fetch"
	"github.com/pijalu/got/internal/gitlocal"
	"github.com/pijalu/got/internal/publish"
)

// TestCloneWithoutGitOnPath is the CLI acceptance test for the clone half of M18:
// a published snapshot is fetched and checked out with no `git` anywhere on PATH.
// The destination is inferred from the repository ID, just like a Git clone derives
// one from its source. Canonical git then reads the working copy through an absolute path, so the test
// also proves the git-free clone produced an ordinary repository.
func TestCloneWithoutGitOnPath(t *testing.T) {
	gitBin := requireGitBinary(t)
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	head := authorSourceRepository(t, sourceDir)
	pointerPath := filepath.Join(root, "pointer.json")
	seeded := publishSource(t, sourceDir, pointerPath)
	t.Cleanup(seeded.Seeder.Close)

	t.Chdir(root)
	target := filepath.Join(root, seeded.Repository)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOT_CACHE", filepath.Join(root, "cache"))
	// The clone is direct: letting the default daemon policy auto-start the
	// per-user daemon here would register this test's temporary cache with the
	// developer's real daemon state and leave the process behind.
	t.Setenv("GOT_NO_DAEMON", "1")
	if found, err := exec.LookPath("git"); err == nil {
		t.Fatalf("git is still reachable at %s; the test would prove nothing", found)
	}

	// resolve is the third base feature: it reads and verifies the signed
	// snapshot without touching an engine at all, so it must work here too.
	if out := captureRun(t, "resolve", "--pointer", pointerPath); !strings.Contains(out, "ref refs/heads/main "+head) {
		t.Fatalf("got resolve without git = %q, want refs/heads/main at %s", out, head)
	}
	requireRun(t, "clone", "--pointer", pointerPath)
	requireCloneContents(t, target, head)
	requireCanonicalGitReads(t, gitBin, target)
}

// TestResolvePointerChecksExpectedRepository covers #39: --id is both a
// repository-name locator on its own and an identity pin beside --pointer.
func TestResolvePointerChecksExpectedRepository(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	head := authorSourceRepository(t, sourceDir)
	pointerPath := filepath.Join(root, "pointer.json")
	seeded := publishSource(t, sourceDir, pointerPath)
	t.Cleanup(seeded.Seeder.Close)
	t.Setenv("GOT_NO_DAEMON", "1")

	out := captureRun(t, "resolve", "--pointer", pointerPath, "--id", seeded.Repository)
	if !strings.Contains(out, "ref refs/heads/main "+head) {
		t.Fatalf("got resolve with matching identity = %q, want head %s", out, head)
	}
	err := run([]string{"resolve", "--pointer", pointerPath, "--id", "got1wrong"})
	if !errors.Is(err, fetch.ErrRepositoryMismatch) {
		t.Fatalf("got resolve with wrong identity error = %v, want ErrRepositoryMismatch", err)
	}
}

// requireGitBinary returns canonical git's absolute path, captured before PATH is
// scrubbed, or skips the test on a machine with no git to judge with.
func requireGitBinary(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no canonical git available to judge the clone")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("resolve git path: %v", err)
	}
	return abs
}

// authorSourceRepository writes one commit through the backend and returns its id.
func authorSourceRepository(t *testing.T, dir string) string {
	t.Helper()
	repo, err := gitlocal.Init(dir, gitlocal.InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := repo.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("identity: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# clone me\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := repo.Add("README.md"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("initial commit", gitlocal.CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	_, head, err := repo.Head()
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	return head
}

// publishSource publishes the repository and returns the running publication.
func publishSource(t *testing.T, sourceDir, pointerPath string) *publish.Result {
	t.Helper()
	if _, err := publish.Init(filepath.Join(sourceDir, ".git")); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	seeded, err := publish.Publish(ctx, publish.Options{
		RepoPath:    sourceDir,
		PointerPath: pointerPath,
		Now:         func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	return seeded
}

// requireCloneContents asserts the working copy exists at the signed head.
func requireCloneContents(t *testing.T, target, head string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(target, "README.md"))
	if err != nil {
		t.Fatalf("read cloned file: %v", err)
	}
	if got := strings.TrimSpace(string(content)); got != "# clone me" {
		t.Fatalf("cloned content = %q", got)
	}
	cfg, err := os.ReadFile(filepath.Join(target, ".git", "config"))
	if err != nil {
		t.Fatalf("read clone config: %v", err)
	}
	if !strings.Contains(string(cfg), "got::") {
		t.Fatalf("clone origin does not point at the got location:\n%s", cfg)
	}
	if head == "" {
		t.Fatal("source head is empty")
	}
}

// requireCanonicalGitReads has canonical git, addressed absolutely, read the
// clone: the working copy must be a normal repository.
func requireCanonicalGitReads(t *testing.T, gitBin, target string) {
	t.Helper()
	cmd := exec.Command(gitBin, "log", "--oneline")
	cmd.Dir = target
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git log in clone: %v", err)
	}
	if !strings.Contains(string(out), "initial commit") {
		t.Fatalf("git log = %q, want the published commit", out)
	}
}
