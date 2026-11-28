// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestOpenFindsTheRepositoryFromASubdirectory is the discovery rule canonical git
// follows: run from anywhere inside a worktree, the command applies to the
// repository that contains it, and Path() names that root rather than the
// subdirectory.
func TestOpenFindsTheRepositoryFromASubdirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	gittest.InitWorktree(t, dir, "main")
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	repo, err := Open(sub)
	if err != nil {
		t.Fatalf("open subdirectory: %v", err)
	}
	if repo.Path() != dir {
		t.Fatalf("Path = %q, want the repository root %q", repo.Path(), dir)
	}
	requireClean(t, repo)
	requireHeadAgrees(t, repo, dir)

	// Writing through a handle opened from a subdirectory must still land at the
	// root, which is what the resolved path is for.
	writeWorktreeFile(t, dir, "from-sub.txt", "sub\n")
	requireStatus(t, repo, "from-sub.txt")
	if err := repo.Add("from-sub.txt"); err != nil {
		t.Fatalf("add from subdirectory handle: %v", err)
	}
	if _, err := repo.Commit("written from a subdirectory", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	requireCleanInGit(t, dir)
	gittest.Git(t, dir, "fsck", "--strict")
}

// TestOpenRefusesUnsupportedRepositories pins the three shapes §6 puts out of
// scope, each with the remedy in the message and a sentinel a caller can test.
func TestOpenRefusesUnsupportedRepositories(t *testing.T) {
	t.Run("sha256", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "sha256")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if out, err := gittest.GitOutput(dir, "init", "-q", "--object-format=sha256"); err != nil {
			t.Skipf("git cannot create SHA-256 repositories here: %v\n%s", err, out)
		}
		requireOpenRefused(t, dir, ErrSHA256, "sha256")
	})

	t.Run("alternates", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source")
		gittest.InitWorktree(t, source, "main")
		shared := filepath.Join(t.TempDir(), "shared")
		gittest.Git(t, "", "clone", "-q", "--shared", source, shared)
		requireOpenRefused(t, shared, ErrAlternates, "shares its object store")
	})

	t.Run("shallow", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source")
		gittest.InitWorktree(t, source, "main")
		gittest.Commit(t, source, "second.txt", "second\n", "second commit")
		shallow := filepath.Join(t.TempDir(), "shallow")
		gittest.Git(t, "", "clone", "-q", "--depth", "1", "file://"+source, shallow)
		requireOpenRefused(t, shallow, ErrShallow, "truncated history")
	})
}

// TestOpenReportsAMissingRepositoryWithARemedy keeps the common mistake — running
// got outside a repository — actionable.
func TestOpenReportsAMissingRepositoryWithARemedy(t *testing.T) {
	_, err := Open(t.TempDir())
	if !errors.Is(err, ErrNotARepository) {
		t.Fatalf("error = %v, want ErrNotARepository", err)
	}
	if !strings.Contains(err.Error(), "got init") {
		t.Fatalf("error = %v, want it to name the remedy", err)
	}
}

// TestOpenExactDoesNotWalkUp keeps the strict variant strict: a subdirectory is
// not a repository when the caller asked for that exact path.
func TestOpenExactDoesNotWalkUp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	gittest.InitWorktree(t, dir, "main")
	if _, err := OpenExact(filepath.Join(dir, "..")); err == nil {
		// The parent is a temporary directory, not a repository.
		t.Fatal("OpenExact walked up to the repository")
	}
	if _, err := OpenExact(dir); err != nil {
		t.Fatalf("OpenExact on the repository root: %v", err)
	}
}

// requireOpenRefused asserts Open fails with the sentinel and names the remedy.
func requireOpenRefused(t *testing.T, path string, sentinel error, remedy string) {
	t.Helper()
	_, err := Open(path)
	if !errors.Is(err, sentinel) {
		t.Fatalf("open %s: error = %v, want %v", path, err, sentinel)
	}
	if !strings.Contains(err.Error(), remedy) {
		t.Fatalf("error = %v, want it to mention %q", err, remedy)
	}
}
