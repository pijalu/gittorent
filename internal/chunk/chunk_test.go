// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package chunk_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/chunk"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/gitx"
)

// perCommit makes every commit end its own chunk, so a test can assert exact
// chunk counts instead of depending on which commit ids happen to hit a boundary.
var perCommit = chunk.Options{MinBytes: 1, BoundaryRange: 16}

// repo is a throwaway repository plus the runner that drives real Git in it.
type repo struct {
	t      *testing.T
	dir    string
	runner *gitx.Runner
}

// newRepo creates a repository with an initial commit on main.
func newRepo(t *testing.T, dir string) *repo {
	t.Helper()
	gittest.InitWorktree(t, dir, "main")
	return &repo{t: t, dir: dir, runner: newRunner(t)}
}

// cloneRepo clones src into dir, which must not exist yet.
func cloneRepo(t *testing.T, src, dir string) *repo {
	t.Helper()
	gittest.Clone(t, src, dir)
	return &repo{t: t, dir: dir, runner: newRunner(t)}
}

// newRunner returns a git runner or fails the test.
func newRunner(t *testing.T) *gitx.Runner {
	t.Helper()
	runner, err := gitx.New(context.Background())
	if err != nil {
		t.Fatalf("gitx.New: %v", err)
	}
	return runner
}

// commit adds a file holding payload bytes of deterministic content.
func (r *repo) commit(name string, payload int) {
	r.t.Helper()
	gittest.Commit(r.t, r.dir, name, payloadOf(name, payload), "add "+name)
}

// payloadOf returns deterministic, incompressible content of the requested size.
func payloadOf(seed string, size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "%s-%d-%08x\n", seed, i, mix(seed, i))
	}
	return b.String()
}

// mix is a small deterministic hash, so payloads differ without a random source
// that would make a failure hard to reproduce.
func mix(seed string, i int) uint32 {
	h := uint32(2166136261)
	for _, c := range []byte(fmt.Sprintf("%s/%d", seed, i)) {
		h = (h ^ uint32(c)) * 16777619
	}
	return h
}

// publishedRefs resolves the repository and reads its published refs.
func (r *repo) publishedRefs() (map[string]string, string) {
	r.t.Helper()
	ctx := context.Background()
	gitRepo, err := r.runner.Open(ctx, r.dir)
	if err != nil {
		r.t.Fatalf("open %s: %v", r.dir, err)
	}
	refs, err := gitRepo.PublicRefs(ctx)
	if err != nil {
		r.t.Fatalf("public refs: %v", err)
	}
	return refs.Refs, refs.Head
}

// planChunks plans and builds the chunks for this repository.
func (r *repo) planChunks(scratch string, opts chunk.Options) []chunk.Pack {
	r.t.Helper()
	ctx := context.Background()
	gitRepo, err := r.runner.Open(ctx, r.dir)
	if err != nil {
		r.t.Fatalf("open %s: %v", r.dir, err)
	}
	refs, err := gitRepo.PublicRefs(ctx)
	if err != nil {
		r.t.Fatalf("public refs: %v", err)
	}
	packs, err := chunk.PlanRepository(ctx, r.runner, gitRepo, refs.Refs, scratch, opts)
	if err != nil {
		r.t.Fatalf("PlanRepository: %v", err)
	}
	return packs
}

// names returns the content addresses of the packs in order.
func names(packs []chunk.Pack) []string {
	out := make([]string, 0, len(packs))
	for _, pack := range packs {
		out = append(out, pack.Name)
	}
	return out
}

// TestPlanIsDeterministic proves two planning runs over one repository produce the
// same chunks: same boundaries, same bytes, same content addresses.
func TestPlanIsDeterministic(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 6; i++ {
		r.commit(fmt.Sprintf("f%d.txt", i), 256*1024)
	}
	first := r.planChunks(filepath.Join(root, "scratch-a"), perCommit)
	second := r.planChunks(filepath.Join(root, "scratch-b"), perCommit)
	if len(first) == 0 {
		t.Fatal("no chunks planned")
	}
	if got, want := strings.Join(names(second), ","), strings.Join(names(first), ","); got != want {
		t.Fatalf("second plan produced different chunks:\n got %v\nwant %v", got, want)
	}
	for i := range first {
		assertSameBytes(t, first[i], second[i])
	}
}

// TestMinBytesRegroupsCommits proves the size floor keeps small commits together
// instead of emitting one torrent per commit.
func TestMinBytesRegroupsCommits(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	const commits = 10
	for i := 0; i < commits; i++ {
		r.commit(fmt.Sprintf("f%d.txt", i), 32*1024)
	}
	packs := r.planChunks(filepath.Join(root, "scratch"),
		chunk.Options{MinBytes: 1 << 30, BoundaryRange: 16})
	if len(packs) != 1 {
		t.Fatalf("size floor was not honoured: %d chunks, want 1", len(packs))
	}
}

// TestMaxBytesSplitsLargeChunks proves the hard cap closes a chunk before it can
// become an unreasonably large torrent.
func TestMaxBytesSplitsLargeChunks(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	const commits = 6
	for i := 0; i < commits; i++ {
		r.commit(fmt.Sprintf("f%d.txt", i), 128*1024)
	}
	packs := r.planChunks(filepath.Join(root, "scratch"),
		chunk.Options{MinBytes: 1, MaxBytes: 200 * 1024, BoundaryRange: 1})
	if len(packs) < 2 {
		t.Fatalf("hard cap was not honoured: %d chunks, want more than 1", len(packs))
	}
}

// TestForkReusesUpstreamChunks is the G6 acceptance test at unit level: a fork
// with extra commits keeps the upstream chunks byte-for-byte, so it republishes
// only what it added.
func TestForkReusesUpstreamChunks(t *testing.T) {
	root := t.TempDir()
	upstream := newRepo(t, filepath.Join(root, "upstream"))
	const commits = 12
	for i := 0; i < commits; i++ {
		upstream.commit(fmt.Sprintf("f%d.txt", i), 64*1024)
	}
	upstreamPacks := upstream.planChunks(filepath.Join(root, "scratch-upstream"), perCommit)
	if len(upstreamPacks) < 3 {
		t.Fatalf("upstream planned %d chunks, need at least 3 to show reuse", len(upstreamPacks))
	}

	fork := cloneRepo(t, upstream.dir, filepath.Join(root, "fork"))
	fork.commit("fork-only.txt", 64*1024)
	forkPacks := fork.planChunks(filepath.Join(root, "scratch-fork"), perCommit)

	shared := sharedNames(names(upstreamPacks), names(forkPacks))
	if len(shared) != len(upstreamPacks) {
		t.Fatalf("fork reused %d of %d upstream chunks, want all:\nupstream %v\nfork %v",
			len(shared), len(upstreamPacks), names(upstreamPacks), names(forkPacks))
	}
	if len(forkPacks) != len(upstreamPacks)+1 {
		t.Fatalf("fork published %d chunks, want %d (upstream plus its own commit)",
			len(forkPacks), len(upstreamPacks)+1)
	}
	assertSharedBytesEqual(t, upstreamPacks, forkPacks, shared)
}

// TestVerifyReconstructsRefs proves the publisher-side check accepts a faithful
// chunk set and rejects a chunk set that is missing data.
func TestVerifyReconstructsRefs(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 8; i++ {
		r.commit(fmt.Sprintf("f%d.txt", i), 200*1024)
	}
	scratch := filepath.Join(root, "scratch")
	packs := r.planChunks(scratch, perCommit)
	if len(packs) < 3 {
		t.Fatalf("planned %d chunks, need at least 3", len(packs))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	refs, head := r.publishedRefs()
	if err := chunk.Verify(ctx, r.runner, scratch, packs, head, refs); err != nil {
		t.Fatalf("Verify on a complete chunk set: %v", err)
	}
	incomplete := append([]chunk.Pack{}, packs[:1]...)
	incomplete = append(incomplete, packs[2:]...)
	err := chunk.Verify(ctx, r.runner, scratch, incomplete, head, refs)
	if err == nil {
		t.Fatal("Verify accepted a chunk set with a missing chunk")
	}
}

// sharedNames returns the names present in both lists.
func sharedNames(a, b []string) []string {
	inB := make(map[string]struct{}, len(b))
	for _, name := range b {
		inB[name] = struct{}{}
	}
	var shared []string
	for _, name := range a {
		if _, ok := inB[name]; ok {
			shared = append(shared, name)
		}
	}
	return shared
}

// assertSharedBytesEqual checks that every shared name really holds the same bytes
// on both sides, which is what makes their torrents share an info-hash.
func assertSharedBytesEqual(t *testing.T, upstream, fork []chunk.Pack, shared []string) {
	t.Helper()
	want := make(map[string]chunk.Pack, len(upstream))
	for _, pack := range upstream {
		want[pack.Name] = pack
	}
	got := make(map[string]chunk.Pack, len(fork))
	for _, pack := range fork {
		got[pack.Name] = pack
	}
	for _, name := range shared {
		assertSameBytes(t, want[name], got[name])
	}
}

// assertSameBytes checks two packs share a content address and the same bytes.
func assertSameBytes(t *testing.T, a, b chunk.Pack) {
	t.Helper()
	if a.SHA256 != b.SHA256 || a.Size != b.Size {
		t.Fatalf("packs differ: %s (%d bytes) vs %s (%d bytes)", a.SHA256, a.Size, b.SHA256, b.Size)
	}
	left, err := os.ReadFile(a.Path)
	if err != nil {
		t.Fatalf("read %s: %v", a.Path, err)
	}
	right, err := os.ReadFile(b.Path)
	if err != nil {
		t.Fatalf("read %s: %v", b.Path, err)
	}
	if string(left) != string(right) {
		t.Fatalf("packs %s and %s share a digest but not bytes", a.Path, b.Path)
	}
}

// TestIdenticalContentSharesChunkTorrents proves the criterion across two
// *unrelated* repositories: identical objects produce identical chunk bytes, so
// the same content address — and therefore the same torrent info-hash once
// staged — appears in both.
func TestIdenticalContentSharesChunkTorrents(t *testing.T) {
	root := t.TempDir()
	first := newRepo(t, filepath.Join(root, "first"))
	second := newRepo(t, filepath.Join(root, "second"))
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("shared-%d.txt", i)
		first.commit(name, 64*1024)
		second.commit(name, 64*1024)
	}
	firstPacks := first.planChunks(filepath.Join(root, "scratch-first"), perCommit)
	secondPacks := second.planChunks(filepath.Join(root, "scratch-second"), perCommit)
	if firstHead, secondHead := gittest.Head(t, first.dir), gittest.Head(t, second.dir); firstHead != secondHead {
		t.Fatalf("fixtures diverged: %s vs %s", firstHead, secondHead)
	}
	if len(firstPacks) != len(secondPacks) {
		t.Fatalf("plans differ in length: %d vs %d", len(firstPacks), len(secondPacks))
	}
	shared := sharedNames(names(firstPacks), names(secondPacks))
	if len(shared) != len(firstPacks) {
		t.Fatalf("unrelated repositories with identical content share %d of %d chunks",
			len(shared), len(firstPacks))
	}
	assertSharedBytesEqual(t, firstPacks, secondPacks, shared)
}
