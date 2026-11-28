// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// This file is the G7 acceptance test: it publishes a repository shaped like a
// real project — several branches, a nested branch name, an annotated tag and a
// large incompressible binary blob — and drives the whole seeding/download path
// with canonical git in a separate process and a cache of its own. The earlier
// tests prove the mechanism on a one-commit skeleton; this one proves the claim
// a user cares about: "my repository clones back intact".

// repositoryA is a source repository with a realistic history, plus the object
// ids a client must be able to reproduce.
type repositoryA struct {
	*harness
	mainHead    string
	featureHead string
	releaseHead string
	// tags are the annotated tags the client must see as tag objects, in the
	// order they were created.
	tags []gitTag
	// blobPath is repository-relative, blobSHA256 is its content digest.
	blobPath   string
	blobSHA256 string
}

// gitTag is one annotated tag: the tag object and the commit it peels to.
type gitTag struct {
	name   string
	oid    string
	commit string
}

// tag records the annotated tag name created at the repository's current HEAD.
func (a *repositoryA) tag(t *testing.T, name string) gitTag {
	t.Helper()
	gittest.Git(t, a.repoDir, "tag", "-a", name, "-m", "release "+name)
	return gitTag{
		name:   name,
		oid:    strings.TrimSpace(gittest.Git(t, a.repoDir, "rev-parse", name)),
		commit: strings.TrimSpace(gittest.Git(t, a.repoDir, "rev-parse", name+"^{commit}")),
	}
}

// newRepositoryA builds the realistic source repository: main with a binary blob
// and text history, a nested feature branch, a release branch and an annotated
// tag on the published head.
func newRepositoryA(t *testing.T) *repositoryA {
	t.Helper()
	a := &repositoryA{harness: newHarness(t)}

	// Enough incompressible binary payload to cross the planner's chunk size
	// floor (1 MiB) several times: text-only fixtures never exercise binary
	// objects, deltas or a transfer that spans more than one chunk torrent.
	a.blobPath = "assets/logo.bin"
	blob := incompressibleBytes(0x9e3779b97f4a7c15, 384*1024)
	sum := sha256.Sum256(blob)
	a.blobSHA256 = hex.EncodeToString(sum[:])
	commitFile(t, a.repoDir, a.blobPath, blob, "add binary asset")
	for i := 1; i <= 6; i++ {
		asset := fmt.Sprintf("assets/data-%02d.bin", i)
		commitFile(t, a.repoDir, asset, incompressibleBytes(uint64(i)*0x9e3779b97f4a7c15, 420*1024),
			fmt.Sprintf("add binary asset %d", i))
	}

	gittest.Commit(t, a.repoDir, "docs/usage.md", "# usage\n\nrun `got publish`\n", "document usage")
	gittest.Commit(t, a.repoDir, "README.md", "# repository A\n\nreal history\n", "expand readme")
	a.mainHead = gittest.Head(t, a.repoDir)

	a.tags = append(a.tags, a.tag(t, "v1.0.0"))

	gittest.Git(t, a.repoDir, "checkout", "-q", "-b", "feature/nested")
	gittest.Commit(t, a.repoDir, "feature/one.txt", "feature one\n", "feature: one")
	a.featureHead = gittest.Commit(t, a.repoDir, "feature/two.txt", "feature two\n", "feature: two")

	gittest.Git(t, a.repoDir, "checkout", "-q", "main")
	gittest.Git(t, a.repoDir, "checkout", "-q", "-b", "release/2.x")
	a.releaseHead = gittest.Commit(t, a.repoDir, "release.txt", "release branch\n", "release: branch")

	gittest.Git(t, a.repoDir, "checkout", "-q", "main")
	return a
}

// commitFile writes raw bytes and commits them; gittest.Commit is text-oriented.
func commitFile(t *testing.T, dir, file string, content []byte, message string) string {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", file, err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
	gittest.Git(t, dir, "add", "--", file)
	gittest.Git(t, dir, "commit", "-q", "-m", message)
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

// incompressibleBytes returns size pseudo-random bytes from an xorshift stream:
// deterministic across runs and platforms, and no compressible structure.
func incompressibleBytes(seed uint64, size int) []byte {
	buf := make([]byte, size)
	x := seed | 1
	for i := range buf {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		buf[i] = byte(x >> 24)
	}
	return buf
}

// clientEnv is an independent client's environment: its own cache directory and
// the shipped helper on PATH. Nothing of the publisher's state is visible.
func (a *repositoryA) clientEnv(cache string) []string {
	env := a.gitEnv()
	for i, entry := range env {
		if strings.HasPrefix(entry, "GOT_CACHE=") {
			env[i] = "GOT_CACHE=" + cache
		}
	}
	return env
}

// clientGit runs canonical git as a separate process with a private cache.
func (a *repositoryA) clientGit(cache, dir string, args ...string) (string, error) {
	a.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = a.clientEnv(cache)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// mustClientGit runs clientGit and fails the test on error.
func (a *repositoryA) mustClientGit(cache, dir string, args ...string) string {
	a.t.Helper()
	out, err := a.clientGit(cache, dir, args...)
	if err != nil {
		a.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// assertIntactCopy proves a client working copy is a complete, fsck-clean copy of
// everything the publication signed: every branch, the annotated tag and the
// binary blob's exact bytes.
func (a *repositoryA) assertIntactCopy(t *testing.T, cloneDir string) {
	t.Helper()

	a.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if status := strings.TrimSpace(a.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("client copy is dirty:\n%s", status)
	}

	for ref, want := range map[string]string{
		"refs/remotes/origin/main":           a.mainHead,
		"refs/remotes/origin/feature/nested": a.featureHead,
		"refs/remotes/origin/release/2.x":    a.releaseHead,
	} {
		if got := strings.TrimSpace(a.mustGit(cloneDir, "rev-parse", ref)); got != want {
			t.Fatalf("%s = %s, want %s", ref, got, want)
		}
	}
	if got := strings.TrimSpace(a.mustGit(cloneDir, "rev-parse", "HEAD")); got != a.mainHead {
		t.Fatalf("HEAD = %s, want published head %s", got, a.mainHead)
	}

	// Every tag must arrive as the annotated tag object, not silently flattened
	// to its commit by the transport.
	for _, tag := range a.tags {
		if kind := strings.TrimSpace(a.mustGit(cloneDir, "cat-file", "-t", tag.oid)); kind != "tag" {
			t.Fatalf("tag object %s has type %q in the client, want tag", tag.oid, kind)
		}
		if peeled := strings.TrimSpace(a.mustGit(cloneDir, "rev-parse", tag.name+"^{commit}")); peeled != tag.commit {
			t.Fatalf("tag %s peels to %s, want %s", tag.name, peeled, tag.commit)
		}
		if ref := strings.TrimSpace(a.mustGit(cloneDir, "rev-parse", "refs/tags/"+tag.name)); ref != tag.oid {
			t.Fatalf("refs/tags/%s = %s, want annotated tag object %s", tag.name, ref, tag.oid)
		}
	}

	// Bytes on disk must equal the bytes committed, not merely hash correctly
	// inside the object database.
	data, err := os.ReadFile(filepath.Join(cloneDir, a.blobPath))
	if err != nil {
		t.Fatalf("client copy is missing %s: %v", a.blobPath, err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != a.blobSHA256 {
		t.Fatalf("%s is %d bytes in the client but content differs from the source", a.blobPath, len(data))
	}
}

// cacheIsPopulated proves the client really downloaded through its own cache
// instead of reading the publisher's staging directory.
func cacheIsPopulated(t *testing.T, cache string) {
	t.Helper()
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) == 0 {
		t.Fatalf("client cache %s is empty (%v), so the clone did not go through it", cache, err)
	}
}

// TestE2ERealisticHistoryClone is the G7 acceptance test for the pointer path: a
// realistic repository is published, an independent client (own process, own
// cache) clones it, fsck-checks it strictly, and then sees an update through
// fetch + pull --ff-only.
func TestE2ERealisticHistoryClone(t *testing.T) {
	a := newRepositoryA(t)
	first := a.publish()

	// The publication must be multi-chunk, otherwise this test does not exercise
	// a transfer that spans several torrents.
	if len(first.Chunks) < 3 {
		t.Fatalf("repository A published %d chunks, need at least 3", len(first.Chunks))
	}

	// The publication must cover every branch and the annotated tag object, not
	// just the head commit.
	for ref, want := range map[string]string{
		"refs/heads/main":           a.mainHead,
		"refs/heads/feature/nested": a.featureHead,
		"refs/heads/release/2.x":    a.releaseHead,
		"refs/tags/v1.0.0":          a.tags[0].oid,
	} {
		if got := first.Snapshot.Refs[ref]; got != want {
			t.Fatalf("published %s = %q, want %q (snapshot refs: %v)", ref, got, want, first.Snapshot.Refs)
		}
	}

	cache := filepath.Join(a.root, "client-cache")
	cloneDir := filepath.Join(a.root, "client")
	if out, err := a.clientGit(cache, a.root, "clone", a.remote(), cloneDir); err != nil {
		t.Fatalf("client git clone: %v\n%s", err, out)
	}
	a.assertIntactCopy(t, cloneDir)
	cacheIsPopulated(t, cache)

	// Publish an update: main advances, the feature branch advances, a new
	// annotated tag appears.
	gittest.Commit(t, a.repoDir, "CHANGELOG.md", "# changelog\n\n- 1.1.0\n", "changelog for 1.1")
	a.mainHead = gittest.Head(t, a.repoDir)
	a.tags = append(a.tags, a.tag(t, "v1.1.0"))

	gittest.Git(t, a.repoDir, "checkout", "-q", "feature/nested")
	a.featureHead = gittest.Commit(t, a.repoDir, "feature/three.txt", "feature three\n", "feature: three")
	gittest.Git(t, a.repoDir, "checkout", "-q", "main")

	second := a.publish()
	if second.Sequence != first.Sequence+1 {
		t.Fatalf("update published sequence %d, want %d", second.Sequence, first.Sequence+1)
	}

	// Fetch over the same cache, then fast-forward the checked-out branch.
	if out := a.mustClientGit(cache, cloneDir, "fetch"); strings.Contains(out, "fatal") {
		t.Fatalf("client git fetch reported a fatal error:\n%s", out)
	}
	pull := a.mustClientGit(cache, cloneDir, "pull", "--ff-only")
	if !strings.Contains(pull, "Fast-forward") && !strings.Contains(pull, a.mainHead[:7]) {
		t.Fatalf("client git pull --ff-only output:\n%s", pull)
	}
	a.assertIntactCopy(t, cloneDir)
	if head := strings.TrimSpace(a.mustGit(cloneDir, "rev-parse", "HEAD")); head != a.mainHead {
		t.Fatalf("after pull HEAD = %s, want %s", head, a.mainHead)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "CHANGELOG.md")); err != nil {
		t.Fatalf("pull did not materialise CHANGELOG.md: %v", err)
	}
}

// TestE2ERealisticHistoryMagnetClone proves the same realistic repository is
// cloneable from nothing but the magnet link a publisher prints.
func TestE2ERealisticHistoryMagnetClone(t *testing.T) {
	a := newRepositoryA(t)
	publisher := startProcess(t, a.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", a.repoDir, "--pointer", a.pointer)
	link := a.magnetFrom(t, publisher)
	if err := magnetRoundTrip(t, link); err != nil {
		t.Fatalf("publish printed an unusable magnet: %v", err)
	}

	cache := filepath.Join(a.root, "magnet-client-cache")
	cloneDir := filepath.Join(a.root, "magnet-client")
	clone := startProcess(t, a.clientEnv(cache), filepath.Join(binaries, "got"),
		"clone", "--magnet", link, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone --magnet: %v\n%s", err, clone.output())
	}
	a.assertIntactCopy(t, cloneDir)
	cacheIsPopulated(t, cache)

	// The link alone must also describe the whole ref state, without a clone.
	resolve := startProcess(t, a.clientEnv(cache), filepath.Join(binaries, "got"),
		"resolve", "--magnet", link)
	if err := resolve.wait(); err != nil {
		t.Fatalf("got resolve --magnet: %v\n%s", err, resolve.output())
	}
	out := resolve.output()
	for _, want := range []string{"sequence 1", a.mainHead, "refs/heads/feature/nested", "refs/tags/v1.0.0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("got resolve --magnet output does not mention %q:\n%s", want, out)
		}
	}
}

// TestE2EReresolveIsOfflineAfterFirstClone is the download path's durability
// claim on a realistic history: once a client has fetched a publication, the
// same pointer resolves again with the publisher gone, and a fresh working copy
// can be built from the client's own cache.
func TestE2EReresolveIsOfflineAfterFirstClone(t *testing.T) {
	a := newRepositoryA(t)
	published := a.publish()

	cache := filepath.Join(a.root, "offline-cache")
	first := filepath.Join(a.root, "offline-first")
	if out, err := a.clientGit(cache, a.root, "clone", a.remote(), first); err != nil {
		t.Fatalf("client git clone: %v\n%s", err, out)
	}
	a.assertIntactCopy(t, first)

	// Stop seeding: the only remaining copy of the data is the client's cache.
	published.Seeder.Close()
	offline := filepath.Join(a.root, "offline-second")
	if out, err := a.clientGit(cache, a.root, "clone", a.remote(), offline); err != nil {
		t.Fatalf("offline clone from cache: %v\n%s", err, out)
	}
	a.assertIntactCopy(t, offline)
}
