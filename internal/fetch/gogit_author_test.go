// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// TestGoGitAuthoredRepositoryPublishesAndClones is the join between the two halves
// of §3.4: a repository written entirely by the go-git backend must publish
// through the canonical-git path and come back as a verified mirror that canonical
// git opens. It is the test that keeps the boundary honest end to end — the
// porcelain owns the worktree, but the published bytes stay canonical.
func TestGoGitAuthoredRepositoryPublishesAndClones(t *testing.T) {
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	repo := authorWithGoGit(t, sourceDir)
	branchHead, tagHead := authorHistory(t, repo, sourceDir)

	pointerPath := filepath.Join(root, "pointer.json")
	gitDir := strings.TrimSpace(gittest.Git(t, sourceDir, "rev-parse", "--absolute-git-dir"))
	if _, err := publish.Init(gitDir); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	runPublish(t, sourceDir, pointerPath)

	result := fetchAuthored(t, root, pointerPath)
	requireMirrorMatches(t, result, filepath.Join(root, "cache"), branchHead, tagHead)
	gittest.Git(t, result.MirrorDir, "fsck", "--strict", "--no-dangling", "--no-progress")
}

// authorWithGoGit creates a repository at dir with the go-git backend and returns
// the handle history is written through.
func authorWithGoGit(t *testing.T, dir string) *gitlocal.Repo {
	t.Helper()
	repo, err := gitlocal.Init(dir, gitlocal.InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init through go-git: %v", err)
	}
	if err := repo.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("set identity: %v", err)
	}
	return repo
}

// authorHistory writes two commits plus an annotated tag through the backend and
// returns the branch head and the commit the tag points at.
func authorHistory(t *testing.T, repo *gitlocal.Repo, dir string) (string, string) {
	t.Helper()
	commitThroughGoGit(t, repo, dir, "README.md", "# go-git authored\n", "initial commit")
	if err := repo.CreateTag("v1", "first release\n"); err != nil {
		t.Fatalf("create tag: %v", err)
	}
	tagHead := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
	commitThroughGoGit(t, repo, dir, "second.txt", "second\n", "second commit")
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD")), tagHead
}

// commitThroughGoGit writes one file and commits it, so every commit above comes
// from the backend and not from canonical git.
func commitThroughGoGit(t *testing.T, repo *gitlocal.Repo, dir, name, content, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	if err := repo.Add(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit(message, gitlocal.CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// fetchAuthored runs the consumer half against a fresh cache and returns its
// result, whose MirrorDir is the verified bare mirror.
func fetchAuthored(t *testing.T, root, pointerPath string) *fetch.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	result, err := fetch.Fetch(ctx, fetch.Options{
		CacheDir: filepath.Join(root, "cache"),
		Source:   pointer.FileResolver{Path: pointerPath},
		Timeout:  120 * time.Second,
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	t.Cleanup(result.Close)
	return result
}

// requireMirrorMatches asserts the mirror carries the backend-written branch and
// tag, and that the client state records the publication it applied.
func requireMirrorMatches(t *testing.T, result *fetch.Result, cacheRoot, branchHead, tagHead string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.Git(t, result.MirrorDir, "rev-parse", "refs/heads/main")); got != branchHead {
		t.Fatalf("mirror refs/heads/main = %s, want the go-git-written commit %s", got, branchHead)
	}
	if got := strings.TrimSpace(gittest.Git(t, result.MirrorDir, "cat-file", "-t", "refs/tags/v1")); got != "tag" {
		t.Fatalf("mirror refs/tags/v1 is a %q, want the annotated tag object go-git wrote", got)
	}
	if got := strings.TrimSpace(gittest.Git(t, result.MirrorDir, "rev-parse", "refs/tags/v1^{commit}")); got != tagHead {
		t.Fatalf("mirror tag target = %s, want %s", got, tagHead)
	}
	saved, err := state.LoadClient(fetch.RepoDir(cacheRoot, result.Repository))
	if err != nil {
		t.Fatalf("load client state: %v", err)
	}
	if saved == nil || saved.Sequence != 1 {
		t.Fatalf("client state = %+v, want sequence 1", saved)
	}
}
