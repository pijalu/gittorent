// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// hostilePublication is an attacker-controlled pointer built with the
// publisher's own key, which lets tests exercise everything except signatures.
type hostilePublication struct {
	pointerPath string
	metainfoAt  string
	seeder      *torrentx.Seeder
}

// key loads the publisher's real signing key.
func (h *harness) key(t *testing.T) *identity.Key {
	t.Helper()
	gitDir := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "--absolute-git-dir"))
	key, err := publish.LoadKey(gitDir)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	return key
}

// stageSignedArtifact ingests content as an artifact and starts seeding it.
func (h *harness) stageSignedArtifact(t *testing.T, content []byte, name string) (artifact.Descriptor, *torrentx.Seeder) {
	t.Helper()
	srcDir := filepath.Join(h.root, "hostile-src")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatalf("create hostile source dir: %v", err)
	}
	src := filepath.Join(srcDir, name)
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatalf("write hostile artifact: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(h.root, "hostile-stage"))
	if err != nil {
		t.Fatalf("staging dir: %v", err)
	}
	desc, err := staging.Ingest(src, name)
	if err != nil {
		t.Fatalf("ingest hostile artifact: %v", err)
	}
	seeder, err := torrentx.Seed(t.Context(), staging.Path(), "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("seed hostile artifact: %v", err)
	}
	t.Cleanup(seeder.Close)
	return desc, seeder
}

// publishHostile signs a snapshot that names desc and writes a pointer to it.
// mutate can adjust the snapshot (sequence, previous, refs) before signing.
func (h *harness) publishHostile(t *testing.T, label string, desc artifact.Descriptor, peers []string,
	mutate func(*snapshot.Snapshot),
) *hostilePublication {
	t.Helper()
	base := h.result.Snapshot
	snap := *base
	snap.Sequence = base.Sequence + 1
	previous := h.result.Digest
	snap.Previous = &previous
	snap.Artifacts = []snapshot.Artifact{{
		Kind:          snapshot.KindGitPack,
		Role:          snapshot.RoleBase,
		InfoHash:      desc.InfoHash,
		SHA256:        desc.SHA256,
		Size:          desc.Size,
		CreationToken: snap.Sequence,
	}}
	if mutate != nil {
		mutate(&snap)
	}
	snap.Signature = ""
	if err := snap.Sign(h.key(t)); err != nil {
		t.Fatalf("sign hostile snapshot: %v", err)
	}
	snapshotPath := filepath.Join(h.root, label+"-snapshot.json")
	encoded, err := snap.Encode()
	if err != nil {
		t.Fatalf("encode hostile snapshot: %v", err)
	}
	if err := os.WriteFile(snapshotPath, encoded, 0o600); err != nil {
		t.Fatalf("write hostile snapshot: %v", err)
	}
	metainfoPath := filepath.Join(h.root, label+".torrent")
	if err := os.WriteFile(metainfoPath, desc.Metainfo, 0o600); err != nil {
		t.Fatalf("write hostile metainfo: %v", err)
	}
	digest, err := snap.Digest()
	if err != nil {
		t.Fatalf("hostile digest: %v", err)
	}
	doc := pointer.Pointer{
		Format:         pointer.Format,
		Repository:     snap.Repository,
		Sequence:       snap.Sequence,
		Snapshot:       snapshotPath,
		SnapshotSHA256: digest,
		Artifacts:      []pointer.ArtifactLink{{InfoHash: desc.InfoHash, Torrent: metainfoPath}},
		Peers:          peers,
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode hostile pointer: %v", err)
	}
	pointerPath := filepath.Join(h.root, label+"-pointer.json")
	if err := os.WriteFile(pointerPath, data, 0o600); err != nil {
		t.Fatalf("write hostile pointer: %v", err)
	}
	return &hostilePublication{pointerPath: pointerPath, metainfoAt: metainfoPath}
}

// TestE2ERollbackIsRejected proves a correctly signed older snapshot cannot
// overwrite a newer verified state through real git.
func TestE2ERollbackIsRejected(t *testing.T) {
	h := newHarness(t)
	h.publish()
	cloneDir := filepath.Join(h.root, "clone")
	if out, err := h.git(h.root, "clone", h.remote(), cloneDir); err != nil {
		t.Fatalf("git clone: %v\n%s", err, out)
	}
	oldPointer, err := os.ReadFile(h.pointer)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	secondHead := gittest.Commit(t, h.repoDir, "second.txt", "second\n", "second commit")
	h.publish()
	if out := h.mustGit(cloneDir, "fetch"); strings.Contains(out, "fatal") {
		t.Fatalf("fetch of sequence 2 failed:\n%s", out)
	}
	h.mustGit(cloneDir, "merge", "--ff-only", "origin/main")

	if err := os.WriteFile(h.pointer, oldPointer, 0o644); err != nil {
		t.Fatalf("restore old pointer: %v", err)
	}
	out, err := h.git(cloneDir, "fetch")
	if err == nil {
		t.Fatalf("git fetch accepted a rolled-back pointer:\n%s", out)
	}
	if !strings.Contains(out, "rollback") {
		t.Fatalf("fetch failure does not mention rollback:\n%s", out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "origin/main")); head != secondHead {
		t.Fatalf("verified ref moved to %s after a rejected rollback, want %s", head, secondHead)
	}
}

// TestE2EEqualSequenceConflictRejected proves two different snapshots claiming
// one sequence are a fatal conflict rather than a silent overwrite.
func TestE2EEqualSequenceConflictRejected(t *testing.T) {
	h := newHarness(t)
	h.publish()
	cloneDir := filepath.Join(h.root, "clone")
	if out, err := h.git(h.root, "clone", h.remote(), cloneDir); err != nil {
		t.Fatalf("git clone: %v\n%s", err, out)
	}
	h.publish()
	if out := h.mustGit(cloneDir, "fetch"); strings.Contains(out, "fatal") {
		t.Fatalf("fetch of sequence 2 failed:\n%s", out)
	}

	// A second, validly signed snapshot for the same sequence but different bytes.
	desc := h.result.Chunks[0]
	conflict := h.publishHostile(t, "conflict", desc, h.result.Seeder.Addrs(), func(s *snapshot.Snapshot) {
		s.Sequence = h.result.Sequence
		s.PublishedAt = "2026-12-01T00:00:00Z"
	})
	out, err := h.git(cloneDir, "fetch", "got::"+conflict.pointerPath)
	if err == nil {
		t.Fatalf("git fetch accepted a conflicting snapshot for the same sequence:\n%s", out)
	}
	if !strings.Contains(out, "conflicting snapshot") {
		t.Fatalf("fetch failure does not explain the conflict:\n%s", out)
	}
}

// TestE2EForgedSnapshotRejected proves an altered snapshot fails signature
// verification before anything is downloaded.
func TestE2EForgedSnapshotRejected(t *testing.T) {
	h := newHarness(t)
	h.publish()
	data, err := os.ReadFile(h.result.SnapshotPath)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	// Alter only an informational field so the record stays structurally valid
	// and the signature check is what must reject it.
	forged := bytes.Replace(data, []byte(h.result.Snapshot.PublishedAt), []byte("2027-01-01T00:00:00Z"), 1)
	if bytes.Equal(forged, data) {
		t.Fatal("failed to alter the snapshot")
	}
	forgedPath := filepath.Join(h.root, "forged-snapshot.json")
	if err := os.WriteFile(forgedPath, forged, 0o600); err != nil {
		t.Fatalf("write forged snapshot: %v", err)
	}
	forgedPointer := filepath.Join(h.root, "forged-pointer.json")
	doc := pointer.Pointer{
		Format:         pointer.Format,
		Repository:     h.result.Repository,
		Sequence:       h.result.Sequence,
		Snapshot:       forgedPath,
		SnapshotSHA256: h.result.Digest,
		Artifacts:      []pointer.ArtifactLink{{InfoHash: h.result.Chunks[0].InfoHash, Torrent: h.result.Chunks[0].Path + ".torrent"}},
		Peers:          h.result.Seeder.Addrs(),
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode pointer: %v", err)
	}
	if err := os.WriteFile(forgedPointer, encoded, 0o600); err != nil {
		t.Fatalf("write forged pointer: %v", err)
	}
	out, err := h.git(h.root, "ls-remote", "got::"+forgedPointer)
	if err == nil {
		t.Fatalf("ls-remote accepted a forged snapshot:\n%s", out)
	}
	if !strings.Contains(strings.ToLower(out), "signature") {
		t.Fatalf("failure does not mention the signature:\n%s", out)
	}
}

// TestE2EPathTraversalMetainfoRejected proves a metainfo whose name escapes the
// data directory is refused, and that nothing lands outside the cache.
func TestE2EPathTraversalMetainfoRejected(t *testing.T) {
	h := newHarness(t)
	h.publish()
	content := []byte("not a pack, just bytes\n")
	desc, _ := h.stageSignedArtifact(t, content, "chunk-escape.pack")
	hostile := desc
	hostile.Metainfo = metainfoWithName(t, desc.Metainfo, "../escaped.pack")
	hostile.InfoHash = infoHashOf(t, hostile.Metainfo)

	pub := h.publishHostile(t, "traversal", hostile, []string{"127.0.0.1:1"}, nil)
	out, err := h.git(h.root, "ls-remote", "got::"+pub.pointerPath)
	if err == nil {
		t.Fatalf("ls-remote accepted a path-traversal metainfo:\n%s", out)
	}
	if !strings.Contains(out, "unsafe metainfo") {
		t.Fatalf("failure does not mention unsafe metainfo:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(h.root, "escaped.pack")); err == nil {
		t.Fatal("a traversal artifact escaped the cache directory")
	}
}

// TestE2ECorruptArtifactRejected is the corrupt-chunk case: the publisher signs a
// snapshot whose artifact is not a Git pack, so the transfer and digest are fine
// but canonical `git index-pack` refuses the payload.
func TestE2ECorruptArtifactRejected(t *testing.T) {
	h := newHarness(t)
	h.publish()
	garbage := make([]byte, 8192)
	for i := range garbage {
		garbage[i] = byte((i * 37) % 253)
	}
	desc, seeder := h.stageSignedArtifact(t, garbage, "chunk-garbage.pack")
	pub := h.publishHostile(t, "corrupt", desc, seeder.Addrs(), nil)

	out, err := h.git(h.root, "ls-remote", "got::"+pub.pointerPath)
	if err == nil {
		t.Fatalf("ls-remote accepted a corrupt artifact:\n%s", out)
	}
	if !strings.Contains(strings.ToLower(out), "chunk") {
		t.Fatalf("failure does not mention the chunk that failed to index:\n%s", out)
	}
	repoDir := filepath.Join(h.cache, "repos", h.result.Repository)
	if _, err := os.Stat(filepath.Join(repoDir, "mirror.git")); err == nil {
		t.Fatal("a mirror was installed from a rejected artifact")
	}
	saved, err := state.LoadClient(repoDir)
	if err != nil {
		t.Fatalf("load client state: %v", err)
	}
	if saved != nil && saved.Sequence > h.result.Sequence {
		t.Fatalf("rejected artifact advanced the verified sequence to %d", saved.Sequence)
	}
}

// metainfoWithName rewrites the torrent name, keeping piece hashes intact.
func metainfoWithName(t *testing.T, data []byte, name string) []byte {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("load metainfo: %v", err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatalf("unmarshal info: %v", err)
	}
	info.Name = name
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("marshal info: %v", err)
	}
	var buf bytes.Buffer
	rewritten := metainfo.MetaInfo{InfoBytes: infoBytes}
	if err := rewritten.Write(&buf); err != nil {
		t.Fatalf("write metainfo: %v", err)
	}
	return buf.Bytes()
}

// infoHashOf computes the v1 info-hash of raw metainfo bytes.
func infoHashOf(t *testing.T, data []byte) string {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("load metainfo: %v", err)
	}
	return mi.HashInfoBytes().HexString()
}
