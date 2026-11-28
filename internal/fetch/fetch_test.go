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
	result, err := fetch.Fetch(ctx, fetch.Options{
		CacheDir: f.cacheRoot,
		Source:   pointer.FileResolver{Path: f.pointerPath},
		Timeout:  120 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	t.Cleanup(result.Close)
	return result, nil
}

// TestFetchHoldsTheCacheLockUntilClose proves the prune contract end to end:
// while a fetch result is alive the cache root's exclusive lock is unavailable,
// and Close hands it over. `got cache prune` requests exactly this lock, so a
// running fetch or serving peer keeps its packs in place.
func TestFetchHoldsTheCacheLockUntilClose(t *testing.T) {
	f := newFixture(t)
	result, err := f.fetch(t)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	acquired := make(chan func(), 1)
	go func() {
		release, err := fetch.LockCache(f.cacheRoot, true)
		if err != nil {
			acquired <- nil
			return
		}
		acquired <- release
	}()
	select {
	case release := <-acquired:
		if release != nil {
			release()
		}
		t.Fatal("an exclusive cache lock was acquired while a fetch result was open")
	case <-time.After(200 * time.Millisecond):
		// Still blocked: the run holds the cache.
	}

	result.Close()

	select {
	case release := <-acquired:
		if release == nil {
			t.Fatal("exclusive cache lock failed after the result was closed")
		}
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("exclusive cache lock never acquired after the result was closed")
	}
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

// TestFetchRejectsAPointerThatNamesOtherBytes proves the pointer's snapshotSha256
// promise is held: a pointer whose snapshot document was swapped for a different
// correctly signed one - or truncated - fails at the digest cross-check instead of
// after every artifact was transferred. The check runs after the signature
// verifies, so it narrows what a locator may name, never what a signature proves.
func TestFetchRejectsAPointerThatNamesOtherBytes(t *testing.T) {
	f := newFixture(t)
	digest := f.seeder.Digest
	if digest == "" {
		t.Fatal("publish result carries no snapshot digest")
	}
	data, err := os.ReadFile(f.pointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	liar := strings.Replace(string(data), digest, strings.Repeat("7", 64), 1)
	if liar == string(data) {
		t.Fatal("the pointer does not carry the snapshot digest, so the test proves nothing")
	}
	if err := os.WriteFile(f.pointerPath, []byte(liar), 0o644); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	if _, err := f.fetch(t); !errors.Is(err, fetch.ErrSnapshotDigest) {
		t.Fatalf("fetch with a lying pointer = %v, want ErrSnapshotDigest", err)
	}
}

// TestFetchLeavesTheMirrorIntactWhenAPeerDisappears is the §9.7 "partial
// availability never corrupts local state" rule: a fetch whose artifacts cannot be
// completed must leave no mirror, no client state and no verified snapshot behind,
// so the next attempt starts from the last good copy.
func TestFetchLeavesTheMirrorIntactWhenAPeerDisappears(t *testing.T) {
	fx := newFixture(t)
	// First fetch succeeds and defines the "last good copy".
	if _, err := fx.fetch(t); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	mirror := fetch.MirrorPath(fx.cacheRoot, fx.seeder.Repository)
	before := gittest.Git(t, mirror, "rev-parse", "HEAD")
	recordBefore, err := state.LoadClient(fetch.RepoDir(fx.cacheRoot, fx.seeder.Repository))
	if err != nil || recordBefore == nil {
		t.Fatalf("load client state after a successful fetch: %v", err)
	}

	// A second publication whose only seeder is gone, offered by a pointer that
	// still names the dead address.
	fx.seeder.Seeder.Close()
	gittest.Commit(t, fx.repoDir, "later.txt", "later\n", "later commit")
	pointerPath := filepath.Join(filepath.Dir(fx.pointerPath), "dead.json")
	runPublish(t, fx.repoDir, pointerPath).Seeder.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err = fetch.Fetch(ctx, fetch.Options{
		CacheDir:   fx.cacheRoot,
		Source:     pointer.FileResolver{Path: pointerPath},
		Timeout:    5 * time.Second,
		Repository: fx.seeder.Repository,
	})
	if err == nil {
		t.Fatal("fetch of an unreachable publication succeeded")
	}
	if after := gittest.Git(t, mirror, "rev-parse", "HEAD"); after != before {
		t.Fatalf("failed fetch moved the mirror: %s -> %s", strings.TrimSpace(before), strings.TrimSpace(after))
	}
	recordAfter, err := state.LoadClient(fetch.RepoDir(fx.cacheRoot, fx.seeder.Repository))
	if err != nil || recordAfter == nil {
		t.Fatalf("client state vanished after a failed fetch: %v", err)
	}
	if recordAfter.Sequence != recordBefore.Sequence || recordAfter.SnapshotDigest != recordBefore.SnapshotDigest {
		t.Fatalf("failed fetch advanced client state to sequence %d digest %s",
			recordAfter.Sequence, recordAfter.SnapshotDigest)
	}
	if _, err := os.Stat(mirror + ".new-" + itoa(os.Getpid())); err == nil {
		t.Fatal("failed fetch left a staging mirror behind")
	}
}

// itoa renders a pid without importing strconv for one call.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := "0123456789"
	var out []byte
	for value > 0 {
		out = append([]byte{digits[value%10]}, out...)
		value /= 10
	}
	return string(out)
}
