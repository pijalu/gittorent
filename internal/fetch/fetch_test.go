// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch_test

import (
	"context"
	"errors"
	"net"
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
	"github.com/pijalu/gittorent/internal/transfer"
)

type fixture struct {
	cacheRoot   string
	repoDir     string
	pointerPath string
	head        string
	seeder      *publish.Result
	// peers goes into every fetch this fixture makes; nil keeps the default.
	peers []string
}

func newFixture(t *testing.T) *fixture {
	return newFixtureListen(t, "")
}

// newFixtureListen is newFixture with an explicit seeder listen address, so a
// test can pin which machine the publication announces ("127.0.0.1:port").
func newFixtureListen(t *testing.T, listenAddr string) *fixture {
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
	result := runPublishListen(t, repoDir, pointerPath, listenAddr)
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
	return runPublishListen(t, repoDir, pointerPath, "")
}

// takeoverSeed closes the fixture's publisher seeder and re-seeds the same
// staged data from a daemon-style transfer engine on its own port — the
// M23.3 handover a clone must ride when the command that published is gone.
// It returns the engine's address, which becomes the only live hint.
func (f *fixture) takeoverSeed(t *testing.T) string {
	t.Helper()
	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(t.TempDir(), "engine"),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	gitDir := strings.TrimSpace(gittest.Git(t, f.repoDir, "rev-parse", "--absolute-git-dir"))
	dataDir := filepath.Join(gitDir, "got", "data")
	entries, rerr := os.ReadDir(dataDir)
	if rerr != nil {
		t.Fatalf("read staged data %s: %v", dataDir, rerr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".torrent") {
			continue
		}
		mi, rderr := os.ReadFile(filepath.Join(dataDir, e.Name()))
		if rderr != nil {
			t.Fatalf("read metainfo %s: %v", e.Name(), rderr)
		}
		if _, serr := engine.Seed(ctx, dataDir, mi); serr != nil {
			t.Fatalf("engine.Seed %s: %v", e.Name(), serr)
		}
	}
	addrs := engine.Addrs()
	if len(addrs) == 0 {
		t.Fatal("engine reports no addresses")
	}
	return addrs[0]
}

// runPublishListen is runPublish with an explicit listen address; empty keeps
// the production default, which listens on every interface.
func runPublishListen(t *testing.T, repoDir, pointerPath, listenAddr string) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    repoDir,
		PointerPath: pointerPath,
		ListenAddr:  listenAddr,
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
		Peers:    f.peers,
		Timeout:  120 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	t.Cleanup(result.Close)
	return result, nil
}

// loopbackOf rewrites the first address the seeder announces to 127.0.0.1, so a
// hint can point at the same port without depending on which interface the
// announce picked.
func loopbackOf(t *testing.T, addr string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("seeder address %q is not host:port", addr)
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// TestFetchReadsPeerHintsFromTheEnvironment pins the no-git clone contract:
// an in-process fetch with no explicit peers still honors GOT_PEERS, the same
// way the remote-helper route does. The publisher seeder closes and a daemon-
// style transfer engine takes the seed over on its own port, so the pointer's
// announce addresses are dead and the environment hint is the only peer that
// can answer — a fetch that drops the hint cannot pass.
func TestFetchReadsPeerHintsFromTheEnvironment(t *testing.T) {
	f := newFixture(t)
	dead := f.seeder.Seeder.Addrs()
	if len(dead) == 0 {
		t.Fatal("seeder reports no announce addresses")
	}
	f.seeder.Seeder.Close()
	t.Setenv("GOT_PEERS", loopbackOf(t, f.takeoverSeed(t)))

	result, err := f.fetch(t)
	if err != nil {
		t.Fatalf("fetch with only a GOT_PEERS hint: %v", err)
	}
	if result.Sequence != 1 {
		t.Fatalf("fetch sequence = %d, want 1", result.Sequence)
	}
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
