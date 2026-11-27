// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

type fixture struct {
	cacheRoot   string
	repoDir     string
	pointerPath string
	head        string
	seeder      *publish.Result
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	repoDir := filepath.Join(root, "source")
	gittest.InitWorktree(t, repoDir, "main")
	head := gittest.Head(t, repoDir)
	gitDir := strings.TrimSpace(gittest.Git(t, repoDir, "rev-parse", "--absolute-git-dir"))
	if _, err := publish.Init(gitDir); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	pointerPath := filepath.Join(root, "pointer.json")
	result := runPublish(t, repoDir, pointerPath)
	return &fixture{
		cacheRoot:   filepath.Join(root, "cache"),
		repoDir:     repoDir,
		pointerPath: pointerPath,
		head:        head,
		seeder:      result,
	}
}

func runPublish(t *testing.T, repoDir, pointerPath string) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    repoDir,
		PointerPath: pointerPath,
		Now:         func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	t.Cleanup(result.Seeder.Close)
	return result
}

func (f *fixture) fetch(t *testing.T) (*fetch.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	return fetch.Fetch(ctx, fetch.Options{
		CacheDir: f.cacheRoot,
		Source:   pointer.FileResolver{Path: f.pointerPath},
		Timeout:  120 * time.Second,
	})
}

// TestFetchAppliesVerifiedMirror is the M5 acceptance test for the consumer
// half: a published snapshot is resolved, its artifact downloaded over a real
// loopback torrent, and applied to a bare mirror that Git can serve.
func TestFetchAppliesVerifiedMirror(t *testing.T) {
	f := newFixture(t)
	result, err := f.fetch(t)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Sequence != 1 || result.UpToDate {
		t.Fatalf("fetch result = sequence %d upToDate %v, want 1/false", result.Sequence, result.UpToDate)
	}
	refs := gittest.Git(t, result.MirrorDir, "for-each-ref", "--format=%(refname) %(objectname)")
	if !strings.Contains(refs, "refs/heads/main "+f.head) {
		t.Fatalf("mirror refs = %q, want refs/heads/main %s", refs, f.head)
	}
	head := strings.TrimSpace(gittest.Git(t, result.MirrorDir, "rev-parse", "HEAD"))
	if head != f.head {
		t.Fatalf("mirror HEAD = %s, want %s", head, f.head)
	}
	// fsck --strict must pass on the applied mirror.
	gittest.Git(t, result.MirrorDir, "fsck", "--strict", "--no-dangling", "--no-progress")

	dir := fetch.RepoDir(f.cacheRoot, result.Repository)
	saved, err := state.LoadClient(dir)
	if err != nil {
		t.Fatalf("load client state: %v", err)
	}
	if saved.Sequence != 1 || saved.SnapshotDigest != result.Digest {
		t.Fatalf("client state = %+v, want sequence 1 digest %s", saved, result.Digest)
	}

	// A second fetch of the same sequence must be a no-op.
	again, err := f.fetch(t)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !again.UpToDate {
		t.Fatal("second fetch of the same sequence was not treated as up to date")
	}
}

// TestFetchRejectsRollback proves the cache refuses an older sequence even when
// the older snapshot is correctly signed, which is the replay attack the state
// file exists to stop.
func TestFetchRejectsRollback(t *testing.T) {
	f := newFixture(t)
	firstPointer, err := os.ReadFile(f.pointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	if _, err := f.fetch(t); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	gittest.Commit(t, f.repoDir, "second.txt", "two\n", "second")
	runPublish(t, f.repoDir, f.pointerPath)
	if _, err := f.fetch(t); err != nil {
		t.Fatalf("fetch of sequence 2: %v", err)
	}
	if err := os.WriteFile(f.pointerPath, firstPointer, 0o644); err != nil {
		t.Fatalf("restore old pointer: %v", err)
	}
	_, err = f.fetch(t)
	if !errors.Is(err, state.ErrRollback) {
		t.Fatalf("fetch of the older pointer = %v, want ErrRollback", err)
	}
}
