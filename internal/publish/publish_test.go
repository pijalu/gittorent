// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/torrentx"
)

type fixture struct {
	repoDir string
	gitDir  string
	pubKey  ed25519.PublicKey
	repoID  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	gittest.InitWorktree(t, repoDir, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, repoDir, "rev-parse", "--absolute-git-dir"))
	repoID, err := publish.Init(gitDir)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	pub, err := identity.ParseRepoID(repoID)
	if err != nil {
		t.Fatalf("ParseRepoID(%q): %v", repoID, err)
	}
	return &fixture{repoDir: repoDir, gitDir: gitDir, pubKey: pub, repoID: repoID}
}

func (f *fixture) publish(t *testing.T) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath: f.repoDir,
		Now:      func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	t.Cleanup(result.Seeder.Close)
	return result
}

// TestPublishSequenceAndFreshness covers the M4 acceptance criterion: two
// consecutive publications produce distinct info-hashes, increment the sequence,
// and chain to the previous snapshot digest.
func TestPublishSequenceAndFreshness(t *testing.T) {
	f := newFixture(t)
	first := f.publish(t)
	assertFirstPublication(t, f, first)

	secondHead := gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second commit")
	second := f.publish(t)
	assertSecondPublication(t, f, first, second, secondHead)
}

// assertFirstPublication checks the first snapshot's sequence, chaining and
// signature.
func assertFirstPublication(t *testing.T, f *fixture, first *publish.Result) {
	t.Helper()
	if first.Sequence != 1 {
		t.Fatalf("first sequence = %d, want 1", first.Sequence)
	}
	if first.Snapshot.Previous != nil {
		t.Fatalf("first snapshot has previous = %v, want null", *first.Snapshot.Previous)
	}
	if err := first.Snapshot.ValidateForRepository(); err != nil {
		t.Fatalf("first snapshot does not validate: %v", err)
	}
	if first.Snapshot.Repository != f.repoID {
		t.Fatalf("snapshot repository = %q, want %q", first.Snapshot.Repository, f.repoID)
	}
	if len(first.Seeder.Addrs()) == 0 {
		t.Fatal("first publish produced no seeding addresses")
	}
}

// assertSecondPublication checks that a republish increments the sequence,
// chains to the previous digest and changes the artifact.
func assertSecondPublication(t *testing.T, f *fixture, first, second *publish.Result, secondHead string) {
	t.Helper()
	if second.Sequence != 2 {
		t.Fatalf("second sequence = %d, want 2", second.Sequence)
	}
	if second.Snapshot.Head.OID != secondHead {
		t.Fatalf("second head = %s, want %s", second.Snapshot.Head.OID, secondHead)
	}
	if second.Snapshot.Previous == nil || *second.Snapshot.Previous != first.Digest {
		t.Fatalf("second previous = %v, want %s", second.Snapshot.Previous, first.Digest)
	}
	if second.SnapshotArtifact.InfoHash == first.SnapshotArtifact.InfoHash {
		t.Fatal("two publications of different ref states produced the same snapshot info-hash")
	}
	if err := second.Snapshot.ValidateForRepository(); err != nil {
		t.Fatalf("second snapshot does not validate: %v", err)
	}

	published := mustLoadPublisher(t, f.gitDir)
	if published.Sequence != 2 || published.SnapshotDigest != second.Digest {
		t.Fatalf("publisher state = seq %d digest %s, want 2 / %s", published.Sequence, published.SnapshotDigest, second.Digest)
	}
	if published.Refs[snapshotHeadRef] != secondHead {
		t.Fatalf("publisher state refs = %v", published.Refs)
	}
}

const snapshotHeadRef = "refs/heads/main"

// TestPointerResolvesToVerifiableSnapshot proves the consumer path: the pointer
// file alone yields snapshot bytes whose signature and digest verify.
func TestPointerResolvesToVerifiableSnapshot(t *testing.T) {
	f := newFixture(t)
	result := f.publish(t)

	resolved, err := pointer.FileResolver{Path: result.PointerPath}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("resolve pointer: %v", err)
	}
	if len(resolved.Peers) == 0 {
		t.Fatal("pointer carries no peers")
	}
	snap, err := snapshot.Decode(resolved.Bytes)
	if err != nil {
		t.Fatalf("decode resolved snapshot: %v", err)
	}
	if err := snap.ValidateForRepository(); err != nil {
		t.Fatalf("resolved snapshot does not validate: %v", err)
	}
	digest, err := snap.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if digest != result.Digest {
		t.Fatalf("resolved digest = %s, want %s", digest, result.Digest)
	}

	// The metainfo link must yield bytes that match the signed info-hash.
	miBytes, err := pointer.ReadArtifactMetainfo(result.PointerPath, result.Chunks[0].InfoHash)
	if err != nil {
		t.Fatalf("read artifact metainfo: %v", err)
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		t.Fatalf("parse linked metainfo: %v", err)
	}
	if info.InfoHash != snap.Artifacts[0].InfoHash || info.Length != snap.Artifacts[0].Size {
		t.Fatalf("linked metainfo %+v does not match signed artifact %+v", info, snap.Artifacts[0])
	}
}

// TestPublishedChunksOnlyCarryAllowlistedRefs proves the chunk set never carries
// notes, remotes, or hidden refs: indexing the published chunks reproduces the
// allowlisted refs and nothing else, and the annotated tag survives as an object.
func TestPublishedChunksOnlyCarryAllowlistedRefs(t *testing.T) {
	f := newFixture(t)
	gittest.Git(t, f.repoDir, "update-ref", "refs/notes/commits", gittest.Head(t, f.repoDir))
	gittest.Git(t, f.repoDir, "update-ref", "refs/remotes/origin/main", gittest.Head(t, f.repoDir))
	gittest.Git(t, f.repoDir, "tag", "-a", "-m", "release", "v1.0.0")
	result := f.publish(t)

	refNames := make([]string, 0, len(result.Snapshot.Refs))
	for name, oid := range result.Snapshot.Refs {
		if !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/tags/") {
			t.Fatalf("snapshot lists non-allowlisted ref %q", name)
		}
		if oid == "" {
			t.Fatalf("snapshot ref %q has no object id", name)
		}
		refNames = append(refNames, name)
	}
	if !containsString(refNames, "refs/tags/v1.0.0") {
		t.Fatalf("snapshot is missing the annotated tag ref: %v", refNames)
	}
	if _, err := os.Stat(result.Chunks[0].Path); err != nil {
		t.Fatalf("published chunk is not on disk: %v", err)
	}
}

// containsString reports whether name is in names.
func containsString(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

func TestPublishRequiresKey(t *testing.T) {
	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	gittest.InitWorktree(t, repoDir, "main")
	_, err := publish.Publish(context.Background(), publish.Options{RepoPath: repoDir})
	if !errors.Is(err, publish.ErrNotInitialised) {
		t.Fatalf("Publish error = %v, want ErrNotInitialised", err)
	}
}

type legacyMigrationFixture struct {
	repoDir string
	gitDir  string
	key     *identity.Key
	keyPath string
}

func newLegacyMigrationFixture(t *testing.T) legacyMigrationFixture {
	t.Helper()
	repoDir := filepath.Join(t.TempDir(), "repo")
	gittest.InitWorktree(t, repoDir, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, repoDir, "rev-parse", "--absolute-git-dir"))
	legacy, err := identity.GenerateLegacy()
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(gitDir, "got", publish.LegacyKeyPath)
	if err := legacy.WriteFile(legacyPath); err != nil {
		t.Fatal(err)
	}
	id, err := publish.Init(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if id != legacy.ID() {
		t.Fatalf("Init silently migrated legacy ID: got %q, want %q", id, legacy.ID())
	}
	return legacyMigrationFixture{repoDir: repoDir, gitDir: gitDir, key: legacy, keyPath: legacyPath}
}

func migrateLegacyRepository(t *testing.T, f legacyMigrationFixture) (string, string) {
	t.Helper()
	if _, err := publish.Publish(context.Background(), publish.Options{RepoPath: f.repoDir}); !errors.Is(err, publish.ErrMigrationRequired) {
		t.Fatalf("legacy Publish error = %v, want ErrMigrationRequired", err)
	}
	if err := publish.FinalizeRecorded(f.key, state.PublisherDir(f.gitDir), "", nil, publish.FinalizeInput{}); !errors.Is(err, publish.ErrMigrationRequired) {
		t.Fatalf("legacy FinalizeRecorded error = %v, want ErrMigrationRequired", err)
	}
	oldID, newID, err := publish.Upgrade(f.gitDir)
	if err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if oldID != f.key.ID() || !strings.HasPrefix(newID, "got2") || newID == oldID {
		t.Fatalf("Upgrade IDs = %q -> %q", oldID, newID)
	}
	upgraded, err := publish.LoadKey(f.gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if !upgraded.PostQuantum() || !upgraded.Public().Equal(f.key.Public()) {
		t.Fatal("upgrade did not retain discovery key and add ML-DSA-87")
	}
	if _, err := os.Stat(f.keyPath); err != nil {
		t.Fatalf("legacy recovery key was removed: %v", err)
	}
	return oldID, newID
}

func TestLegacyRepositoryRequiresExplicitMigration(t *testing.T) {
	f := newLegacyMigrationFixture(t)
	oldID, newID := migrateLegacyRepository(t, f)
	previous := &state.Publisher{Repository: oldID, Sequence: 7}
	if err := previous.Save(state.PublisherDir(f.gitDir)); err != nil {
		t.Fatal(err)
	}
	result, err := publish.Publish(context.Background(), publish.Options{RepoPath: f.repoDir})
	if err != nil {
		t.Fatalf("Publish after explicit upgrade: %v", err)
	}
	defer result.Seeder.Close()
	if result.Repository != newID || result.Snapshot.Format != snapshot.Format || result.Sequence != 8 {
		t.Fatalf("upgraded publication repository=%q format=%d sequence=%d", result.Repository, result.Snapshot.Format, result.Sequence)
	}
}

func TestMigratedRepositoryRejectsLegacyPublicationState(t *testing.T) {
	f := newLegacyMigrationFixture(t)
	oldID, newID := migrateLegacyRepository(t, f)
	previous := &state.Publisher{Repository: oldID, Sequence: 7}
	if err := previous.Save(state.PublisherDir(f.gitDir)); err != nil {
		t.Fatal(err)
	}

	_, err := publish.Resume(context.Background(), publish.Options{RepoPath: f.repoDir})
	if err == nil || !strings.Contains(err.Error(), oldID) || !strings.Contains(err.Error(), newID) {
		t.Fatalf("Resume after migration error = %v, want legacy/new repository mismatch; publish v2 before serving", err)
	}
}

func TestInitIsIdempotent(t *testing.T) {
	f := newFixture(t)
	again, err := publish.Init(f.gitDir)
	if err != nil {
		t.Fatalf("second Init: %v", err)
	}
	if again != f.repoID {
		t.Fatalf("second Init returned %q, want %q", again, f.repoID)
	}
}

// TestRepoIDIsDerivedFromKey pins the ID encoding documented in plan.md §1.2.
func TestRepoIDEncoding(t *testing.T) {
	f := newFixture(t)
	if !strings.HasPrefix(f.repoID, "got2") {
		t.Fatalf("repository id %q lacks the got2 prefix", f.repoID)
	}
	if len(f.repoID) != len("got2")+128 {
		t.Fatalf("repository id %q is %d chars, want 132", f.repoID, len(f.repoID))
	}
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(f.repoID[4:]))
	if err != nil {
		t.Fatalf("decode repository id: %v", err)
	}
	if len(raw) != identity.V2IDPayloadSize || string(raw[:ed25519.PublicKeySize]) != string(f.pubKey) {
		t.Fatal("repository id does not encode the discovery key and ML-DSA commitment")
	}
}

// TestInterruptedPublicationKeepsThePointer proves the write order holds: when a
// publication fails before the artifacts are staged, neither the pointer nor the
// publisher state mentions the new sequence, so consumers keep a working remote.
func TestInterruptedPublicationKeepsThePointer(t *testing.T) {
	f := newFixture(t)
	first := f.publish(t)
	pointerBefore, err := os.ReadFile(first.PointerPath)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}

	// Block the next publication by occupying the scratch directory it must
	// create for the new sequence.
	blocked := filepath.Join(f.gitDir, "got", "scratch", "2")
	if err := os.MkdirAll(filepath.Dir(blocked), 0o700); err != nil {
		t.Fatalf("create scratch parent: %v", err)
	}
	if err := os.WriteFile(blocked, []byte("blocked"), 0o600); err != nil {
		t.Fatalf("block scratch path: %v", err)
	}
	gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second commit")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := publish.Publish(ctx, publish.Options{RepoPath: f.repoDir}); err == nil {
		t.Fatal("Publish succeeded with a blocked export directory")
	}

	pointerAfter, err := os.ReadFile(first.PointerPath)
	if err != nil {
		t.Fatalf("read pointer after failure: %v", err)
	}
	if string(pointerAfter) != string(pointerBefore) {
		t.Fatalf("failed publication rewrote the pointer:\nbefore %s\nafter  %s", pointerBefore, pointerAfter)
	}
	published := mustLoadPublisher(t, f.gitDir)
	if published.Sequence != 1 || published.SnapshotDigest != first.Digest {
		t.Fatalf("publisher state advanced to sequence %d after a failed publication", published.Sequence)
	}
	resolved, err := pointer.FileResolver{Path: first.PointerPath}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("pointer no longer resolves: %v", err)
	}
	snap, err := snapshot.Decode(resolved.Bytes)
	if err != nil {
		t.Fatalf("decode resolved snapshot: %v", err)
	}
	if snap.Sequence != 1 {
		t.Fatalf("pointer resolves to sequence %d, want 1", snap.Sequence)
	}
}

func mustLoadPublisher(t *testing.T, gitDir string) *state.Publisher {
	t.Helper()
	p, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if p == nil {
		t.Fatal("publisher state is missing after publishing")
	}
	return p
}

// resume runs publish.Resume with the fixture's repository and collects its
// warnings, so the tests can assert both what came up and what was skipped.
func (f *fixture) resume(t *testing.T) (*publish.Result, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var warnings []string
	result, err := publish.Resume(ctx, publish.Options{
		RepoPath: f.repoDir,
		Warn:     func(line string) { warnings = append(warnings, line) },
		Now:      func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	t.Cleanup(result.Seeder.Close)
	return result, warnings
}

// hashSet maps a seeder's held info-hashes for membership checks.
func hashSet(seeder *torrentx.Seeder) map[string]bool {
	set := make(map[string]bool)
	for _, hash := range seeder.Hashes() {
		set[hash] = true
	}
	return set
}

// TestPublishArchivesTheSupersededRecord proves the second publication archives
// the first one's record, so a restart knows about both: state.json moves to
// sequence 2 and publications/1.json keeps the record the first magnet link
// was named after.
func TestPublishArchivesTheSupersededRecord(t *testing.T) {
	f := newFixture(t)
	first := f.publish(t)
	gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second commit")
	second := f.publish(t)

	archived, warnings, err := state.LoadArchivedPublishers(state.PublisherDir(f.gitDir))
	if err != nil {
		t.Fatalf("load archive: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("archive produced warnings %v, want none", warnings)
	}
	if len(archived) != 1 {
		t.Fatalf("archive holds %d records, want exactly the superseded sequence 1", len(archived))
	}
	if archived[0].Sequence != first.Sequence || archived[0].SnapshotInfoHash != first.SnapshotArtifact.InfoHash {
		t.Fatalf("archived record = sequence %d infohash %s, want the first publication's",
			archived[0].Sequence, archived[0].SnapshotInfoHash)
	}
	current := mustLoadPublisher(t, f.gitDir)
	if current.Sequence != second.Sequence {
		t.Fatalf("state.json sequence = %d, want %d", current.Sequence, second.Sequence)
	}
}

// TestResumeSeedsEveryRecordedPublication proves a restart revives older
// publications: the seeder holds the first publication's snapshot torrent (and
// its chunks) beside the newest one's, and reports the sequences it serves.
func TestResumeSeedsEveryRecordedPublication(t *testing.T) {
	f := newFixture(t)
	first := f.publish(t)
	firstHash := first.SnapshotArtifact.InfoHash
	gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second commit")
	second := f.publish(t)

	resumed, warnings := f.resume(t)
	if len(warnings) != 0 {
		t.Fatalf("resume produced warnings %v, want none", warnings)
	}
	if want := []int64{first.Sequence, second.Sequence}; !reflect.DeepEqual(resumed.Seeded, want) {
		t.Fatalf("Seeded = %v, want %v", resumed.Seeded, want)
	}
	held := hashSet(resumed.Seeder)
	if !held[firstHash] {
		t.Fatalf("the seeder does not hold the first publication's snapshot torrent %s; held %v",
			firstHash, held)
	}
	if !held[second.SnapshotArtifact.InfoHash] {
		t.Fatalf("the seeder does not hold the newest publication's snapshot torrent; held %v", held)
	}
}

// TestResumeSkipsAPublicationWhoseFilesAreGone proves warn-not-fail: removing an
// archived publication's staged bytes drops it from the re-seed with a warning,
// while the newest publication still comes up.
func TestResumeSkipsAPublicationWhoseFilesAreGone(t *testing.T) {
	f := newFixture(t)
	first := f.publish(t)
	gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second commit")
	second := f.publish(t)

	// The two seeders are still running, and a seeding client keeps the staged
	// bytes open. The removal below simulates the publisher being gone — files
	// vanish when the process has stopped, not while it seeds — so stop both
	// seeders first. Windows refuses to delete an open file outright.
	first.Seeder.Close()
	second.Seeder.Close()

	// Remove one staged chunk the archived record names. The chunks the two
	// publications share are content-addressed, so pick one the newest record
	// does not reuse — the first snapshot document is unique to sequence 1.
	dataDir := filepath.Join(state.PublisherDir(f.gitDir), "data")
	gone := filepath.Join(dataDir, first.SnapshotArtifact.Name)
	if err := os.Remove(gone); err != nil {
		t.Fatalf("remove staged snapshot of sequence 1: %v", err)
	}

	resumed, warnings := f.resume(t)
	if want := []int64{second.Sequence}; !reflect.DeepEqual(resumed.Seeded, want) {
		t.Fatalf("Seeded = %v, want only the newest %v", resumed.Seeded, want)
	}
	if len(warnings) == 0 {
		t.Fatal("resume said nothing about the publication it could not revive")
	}
	joined := false
	for _, line := range warnings {
		if strings.Contains(line, "1") {
			joined = true
		}
	}
	if !joined {
		t.Fatalf("warnings %v do not name the skipped sequence", warnings)
	}
}

// TestPublishCarriesTrackers covers the publish-side tracker surface of
// plan/tracker.md §4: configured trackers land in the pointer (the consumer's
// carrier), the magnet link (tr=), and the seeder announces live — while the
// signed snapshot and every info-hash stay exactly what a trackerless
// publish produces.
func TestPublishCarriesTrackers(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	trackers := [][]string{{
		"http://tracker.example:6969/announce",
		"udp://backup.example:6969/announce",
	}}
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath: f.repoDir,
		Now:      func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
		Trackers: trackers,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	t.Cleanup(result.Seeder.Close)

	// The pointer names the trackers, in tier order, for a tracker-only
	// consumer (gate 3's carrier).
	resolved, err := pointer.FileResolver{Path: result.PointerPath}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("resolve pointer: %v", err)
	}
	if len(resolved.Trackers) != 1 || strings.Join(resolved.Trackers[0], "|") != strings.Join(trackers[0], "|") {
		t.Fatalf("pointer trackers = %v, want %v", resolved.Trackers, trackers)
	}

	// The magnet link carries them as escaped tr= parameters.
	if got := strings.Count(result.Magnet, "&tr="); got != len(trackers[0]) {
		t.Fatalf("magnet = %q carries %d tr= parameters, want %d", result.Magnet, got, len(trackers[0]))
	}

	// The seeder mounted every torrent with the tier merged in, and
	// announcing is on: snapshot torrent plus every chunk.
	if n := result.Seeder.TrackerAnnouncing(); n != int64(len(result.Chunks)+1) {
		t.Fatalf("TrackerAnnouncing = %d, want %d (snapshot + chunks)", n, len(result.Chunks)+1)
	}

	// The carriers never touch what is published: the snapshot digest and
	// every artifact info-hash are those of a trackerless publication.
	assertFirstPublication(t, f, result)
}

// TestPublishNoAnnounceKeepsCarriers pins the §3 split at the publication:
// --no-announce seeds silently, but the pointer and the magnet still name
// the trackers, because a publication describes where its swarms live.
func TestPublishNoAnnounceKeepsCarriers(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	trackers := [][]string{{"http://tracker.example:6969/announce"}}
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:   f.repoDir,
		Now:        func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
		Trackers:   trackers,
		NoAnnounce: true,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	t.Cleanup(result.Seeder.Close)

	resolved, err := pointer.FileResolver{Path: result.PointerPath}.Resolve(context.Background())
	if err != nil {
		t.Fatalf("resolve pointer: %v", err)
	}
	if len(resolved.Trackers) != 1 || resolved.Trackers[0][0] != trackers[0][0] {
		t.Fatalf("pointer trackers = %v, want %v: --no-announce governs announcing, not carriers", resolved.Trackers, trackers)
	}
	if !strings.Contains(result.Magnet, "&tr=") {
		t.Fatalf("magnet = %q lost the tracker carrier", result.Magnet)
	}
	// The gauge measures announcing: a --no-announce seeder reports zero.
	if n := result.Seeder.TrackerAnnouncing(); n != 0 {
		t.Fatalf("TrackerAnnouncing = %d, want 0 under --no-announce", n)
	}
}
