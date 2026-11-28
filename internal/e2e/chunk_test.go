// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// TestE2EForkKeepsUpstreamChunkTorrents is the G6 acceptance test: a fork with
// extra commits derives the very same chunk torrents for the objects it shares
// with its upstream, and a clone of the fork completes from a peer that holds
// only the upstream's chunks plus a peer that holds only the fork's new chunks.
func TestE2EForkKeepsUpstreamChunkTorrents(t *testing.T) {
	upstream := newHarness(t)
	commitRange(t, upstream.repoDir, "upstream", 0, 24, 500*1024)
	upstreamResult := upstream.publish()
	if len(upstreamResult.Chunks) < 3 {
		t.Fatalf("upstream published %d chunks, need at least 3 to show reuse", len(upstreamResult.Chunks))
	}

	forkResult, forkPointer := publishFork(t, upstream, "fork")
	assertForkReusesChunks(t, upstreamResult, forkResult)

	// Only the fork's new chunks are served by a second peer: everything else in
	// the fork clone must therefore come from the upstream's seeder.
	newChunks := seedOnlyNewChunks(t, forkResult, upstreamResult)
	peers := []string{upstreamResult.Seeder.Addrs()[0], newChunks.Addrs()[0]}
	rewritePointerPeers(t, forkPointer, peers)
	assertPeersPartitionTheFork(t, upstreamResult, newChunks, forkResult)

	cloneDir := cloneFromPointer(t, upstream, forkPointer, "fork-clone")
	assertCloneMatches(t, cloneDir, forkResult.Snapshot.Head.OID)
}

// commitRange adds count commits of payload bytes to dir, all carrying the same
// deterministic content for a given index so a rerun publishes the same objects.
func commitRange(t *testing.T, dir, tag string, from, to, payload int) {
	t.Helper()
	for i := from; i < to; i++ {
		gittest.Commit(t, dir, fmt.Sprintf("%s-%03d.txt", tag, i), bulkPayload(tag, i, payload),
			fmt.Sprintf("%s commit %d", tag, i))
	}
}

// bulkPayload returns size bytes of deterministic, low-compressibility content.
func bulkPayload(tag string, index, size int) string {
	var b strings.Builder
	for line := 0; b.Len() < size; line++ {
		fmt.Fprintf(&b, "%s-%d-line-%d-%016x\n", tag, index, line, hashOf(tag, index, line))
	}
	return b.String()
}

// hashOf is a small deterministic mixer used to vary payload lines.
func hashOf(tag string, index, line int) uint64 {
	h := uint64(1469598103934665603)
	for _, c := range []byte(fmt.Sprintf("%s/%d/%d", tag, index, line)) {
		h = (h ^ uint64(c)) * 1099511628211
	}
	return h
}

// publishFork clones the harness repository, adds fork-only commits, initialises a
// publishing key there and publishes it, returning the result and pointer path.
func publishFork(t *testing.T, upstream *harness, label string) (*publish.Result, string) {
	t.Helper()
	forkDir := filepath.Join(upstream.root, label)
	gittest.Clone(t, upstream.repoDir, forkDir)
	commitRange(t, forkDir, label, 0, 2, 120*1024)
	gitDir := strings.TrimSpace(gittest.Git(t, forkDir, "rev-parse", "--absolute-git-dir"))
	if _, err := publish.Init(gitDir); err != nil {
		t.Fatalf("init fork repository: %v", err)
	}
	pointerPath := filepath.Join(upstream.root, label+"-pointer.json")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{RepoPath: forkDir, PointerPath: pointerPath})
	if err != nil {
		t.Fatalf("publish fork: %v", err)
	}
	t.Cleanup(result.Seeder.Close)
	return result, pointerPath
}

// assertForkReusesChunks checks the fork kept the upstream chunk torrents and
// added at least one of its own. The shared chunks are the same content addresses,
// so they are the same torrents, not merely the same bytes.
//
// The tail chunk is the one documented exception: it was closed because the
// upstream had no more commits, and a fork appending commits to that same tip
// regroups it. Every other chunk is decided by content alone and is therefore
// reused.
func assertForkReusesChunks(t *testing.T, upstream, fork *publish.Result) {
	t.Helper()
	shared, added := splitChunks(upstream.Chunks, fork.Chunks)
	if len(shared) < len(upstream.Chunks)-1 {
		t.Fatalf("fork reused %d of %d upstream chunk torrents, want all but the tail chunk:\nupstream %v\nfork %v",
			len(shared), len(upstream.Chunks), chunkNames(upstream.Chunks), chunkNames(fork.Chunks))
	}
	if len(added) == 0 {
		t.Fatalf("fork published no new chunk, so the test proves nothing: %v", chunkNames(fork.Chunks))
	}
	for _, chunk := range shared {
		if chunk.fork.InfoHash != chunk.upstream.InfoHash {
			t.Fatalf("chunk %s has upstream info-hash %s but fork info-hash %s",
				chunk.upstream.Name, chunk.upstream.InfoHash, chunk.fork.InfoHash)
		}
	}
}

// seedOnlyNewChunks starts a seeder that serves exactly the fork chunks the
// upstream does not have, from the fork's own data directory.
func seedOnlyNewChunks(t *testing.T, fork, upstream *publish.Result) *torrentx.Seeder {
	t.Helper()
	_, added := splitChunks(upstream.Chunks, fork.Chunks)
	metainfos := make([][]byte, 0, len(added))
	for _, chunk := range added {
		metainfos = append(metainfos, chunk.fork.Metainfo)
	}
	if len(metainfos) == 0 {
		t.Fatal("fork added no chunk to seed")
	}
	seeder, err := torrentx.Seed(t.Context(), publish.DataDir(forkStateDir(t, fork)), "127.0.0.1:0", metainfos...)
	if err != nil {
		t.Fatalf("seed fork-only chunks: %v", err)
	}
	t.Cleanup(seeder.Close)
	return seeder
}

// forkStateDir is the publisher state directory of a published fork.
func forkStateDir(t *testing.T, result *publish.Result) string {
	t.Helper()
	return filepath.Dir(filepath.Dir(result.Chunks[0].Path))
}

// assertPeersPartitionTheFork proves the two seeders together cover the fork's
// chunk set and neither one alone does, so a completed clone must have taken
// bytes from both.
func assertPeersPartitionTheFork(t *testing.T, upstream *publish.Result, newChunks *torrentx.Seeder,
	fork *publish.Result,
) {
	t.Helper()
	held := make(map[string]struct{})
	for _, infoHash := range newChunks.SeededInfoHashes() {
		held[infoHash] = struct{}{}
	}
	upstreamHashes := make(map[string]struct{}, len(upstream.Chunks))
	for _, chunk := range upstream.Chunks {
		upstreamHashes[chunk.InfoHash] = struct{}{}
		if _, overlap := held[chunk.InfoHash]; overlap {
			t.Fatalf("a chunk is served by both peers: %s", chunk.InfoHash)
		}
		held[chunk.InfoHash] = struct{}{}
	}
	if isSuperset(upstreamHashes, fork.Chunks) {
		t.Fatal("upstream already holds every fork chunk, so the split proves nothing")
	}
	for _, chunk := range fork.Chunks {
		if _, ok := held[chunk.InfoHash]; !ok {
			t.Fatalf("no peer serves fork chunk %s", chunk.InfoHash)
		}
	}
}

// isSuperset reports whether held covers every chunk of the publication.
func isSuperset(held map[string]struct{}, chunks []artifact.Descriptor) bool {
	for _, chunk := range chunks {
		if _, ok := held[chunk.InfoHash]; !ok {
			return false
		}
	}
	return true
}

// rewritePointerPeers replaces the pointer's peer list with the given addresses.
func rewritePointerPeers(t *testing.T, pointerPath string, peers []string) {
	t.Helper()
	data, err := os.ReadFile(pointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	doc, err := pointer.Parse(data)
	if err != nil {
		t.Fatalf("parse pointer: %v", err)
	}
	doc.Peers = peers
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode pointer: %v", err)
	}
	if err := os.WriteFile(pointerPath, append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
}

// cloneFromPointer clones through the got remote helper and returns the new
// working copy, using a cache of its own so nothing is inherited.
func cloneFromPointer(t *testing.T, h *harness, pointerPath, name string) string {
	t.Helper()
	cloneDir := filepath.Join(h.root, name)
	cache := filepath.Join(h.root, name+"-cache")
	env := envWith(h.gitEnv(), "GOT_CACHE="+cache)
	cmd := startProcess(t, env, filepath.Join(binaries, "got"), "clone", "--pointer", pointerPath, cloneDir)
	if err := cmd.wait(); err != nil {
		t.Fatalf("got clone --pointer: %v\n%s", err, cmd.output())
	}
	return cloneDir
}

// assertCloneMatches proves the clone is a complete, fsck-clean copy of the head
// the fork signed.
func assertCloneMatches(t *testing.T, cloneDir, head string) {
	t.Helper()
	h := &harness{t: t}
	if got := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); got != head {
		t.Fatalf("clone HEAD = %s, want signed head %s", got, head)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if status := strings.TrimSpace(h.mustGit(cloneDir, "status", "--porcelain")); status != "" {
		t.Fatalf("clone is dirty:\n%s", status)
	}
}

// sharedChunk pairs the two descriptors of one content address.
type sharedChunk struct {
	upstream artifact.Descriptor
	fork     artifact.Descriptor
}

// splitChunks returns the chunks both publications share and the ones only the
// fork has, matched by content address.
func splitChunks(upstream, fork []artifact.Descriptor) ([]sharedChunk, []sharedChunk) {
	inUpstream := make(map[string]artifact.Descriptor, len(upstream))
	for _, chunk := range upstream {
		inUpstream[chunk.Name] = chunk
	}
	var shared, added []sharedChunk
	for _, chunk := range fork {
		if up, ok := inUpstream[chunk.Name]; ok {
			shared = append(shared, sharedChunk{upstream: up, fork: chunk})
			continue
		}
		added = append(added, sharedChunk{fork: chunk})
	}
	return shared, added
}

// chunkNames lists the content addresses of a publication's chunks.
func chunkNames(chunks []artifact.Descriptor) []string {
	names := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		names = append(names, chunk.Name)
	}
	return names
}

// TestE2EServeReseedsChunkedPublication proves `got serve` re-advertises an
// existing publication: the same sequence, digest and chunk torrents, with a new
// peer address, and a clone still completes from it.
func TestE2EServeReseedsChunkedPublication(t *testing.T) {
	h := newHarness(t)
	commitRange(t, h.repoDir, "serve", 0, 8, 400*1024)
	published := h.publish()
	published.Seeder.Close()
	before := readFingerprint(t, h.pointer)

	server := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "serve",
		"--repo", h.repoDir, "--pointer", h.pointer)
	if err := h.waitForLine(server, "magnet magnet:", 60*time.Second); err != nil {
		t.Fatalf("serve did not advertise the publication: %v\n%s", err, server.output())
	}
	after := readFingerprint(t, h.pointer)
	if after.sequence != before.sequence || after.digest != before.digest {
		t.Fatalf("serve changed the publication: sequence %d -> %d, digest %s -> %s",
			before.sequence, after.sequence, before.digest, after.digest)
	}
	if len(after.chunks) != len(published.Chunks) {
		t.Fatalf("serve advertises %d chunks, published %d", len(after.chunks), len(published.Chunks))
	}
	if before.peers[0] == after.peers[0] {
		t.Fatalf("serve kept the old seeder address %s", before.peers[0])
	}

	cloneDir := cloneFromPointer(t, h, h.pointer, "serve-clone")
	assertCloneMatches(t, cloneDir, published.Snapshot.Head.OID)
}

// fingerprint is what a pointer advertises, for comparing two publications.
type fingerprint struct {
	sequence int64
	digest   string
	chunks   []string
	peers    []string
}

// readFingerprint parses a pointer file into its advertised facts.
func readFingerprint(t *testing.T, pointerPath string) fingerprint {
	t.Helper()
	data, err := os.ReadFile(pointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	doc, err := pointer.Parse(data)
	if err != nil {
		t.Fatalf("parse pointer: %v", err)
	}
	fp := fingerprint{sequence: doc.Sequence, digest: doc.SnapshotSHA256, peers: doc.Peers}
	for _, link := range doc.Artifacts {
		fp.chunks = append(fp.chunks, link.InfoHash)
	}
	return fp
}
