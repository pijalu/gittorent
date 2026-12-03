// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package cache_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/cache"
	"github.com/pijalu/gittorent/internal/chunk"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
)

// fixture is a cache root with one repository at the sequences given, each referencing one
// chunk pack of its own, which is exactly what the fetch path leaves behind.
type fixture struct {
	root string
	id   string
}

// newFixture writes a cache with snapshots for sequences 1..count, one chunk each.
func newFixture(t *testing.T, count int) fixture {
	t.Helper()
	root := t.TempDir()
	id, err := identity.RepoIDFromPayload(make([]byte, identity.IDPayloadSize))
	if err != nil {
		t.Fatal(err)
	}
	dir := fetch.RepoDir(root, id)
	if err := os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700); err != nil {
		t.Fatalf("mkdir snapshots: %v", err)
	}
	if err := os.MkdirAll(fetch.ChunkDir(root), 0o700); err != nil {
		t.Fatalf("mkdir chunks: %v", err)
	}
	for sequence := 1; sequence <= count; sequence++ {
		digest := fmt.Sprintf("%064d", sequence)
		pack := filepath.Join(fetch.ChunkDir(root), chunk.Name(digest))
		if err := os.WriteFile(pack, []byte(strings.Repeat("x", 1024)), 0o600); err != nil {
			t.Fatalf("write pack: %v", err)
		}
		if err := os.WriteFile(pack+".torrent", []byte("d4:infoe"), 0o600); err != nil {
			t.Fatalf("write pack torrent: %v", err)
		}
		document := snapshot.Snapshot{
			Format:       snapshot.Format,
			Repository:   id,
			Sequence:     int64(sequence),
			ObjectFormat: "sha1",
			Head:         snapshot.Head{OID: strings.Repeat("a", 40), Ref: "refs/heads/main"},
			Refs:         map[string]string{"refs/heads/main": strings.Repeat("a", 40)},
			Artifacts: []snapshot.Artifact{{
				Kind:     "chunk",
				Role:     "chunk",
				InfoHash: strings.Repeat("b", 40),
				SHA256:   digest,
				Size:     1024,
			}},
			PublishedAt: "2026-11-28T00:00:00Z",
		}
		data, err := document.Encode()
		if err != nil {
			t.Fatalf("encode snapshot %d: %v", sequence, err)
		}
		path := filepath.Join(dir, "snapshots", fmt.Sprintf("%d.json", sequence))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write snapshot %d: %v", sequence, err)
		}
	}
	client := state.Client{Format: state.Format, Repository: id, Sequence: int64(count),
		SnapshotDigest: strings.Repeat("c", 64)}
	if err := client.Save(dir); err != nil {
		t.Fatalf("save client state: %v", err)
	}
	return fixture{root: root, id: id}
}

// packNames lists the chunk packs currently on disk.
func packNames(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(fetch.ChunkDir(root))
	if err != nil {
		t.Fatalf("read chunks: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), chunk.NameSuffix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// TestDescribeCountsWhatIsOnDisk proves the report an operator sees matches the cache.
func TestDescribeCountsWhatIsOnDisk(t *testing.T) {
	f := newFixture(t, 3)
	info, err := cache.Describe(f.root)
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if len(info.Repositories) != 1 || info.Repositories[0].Highest != 3 {
		t.Fatalf("repositories %+v, want one at sequence 3", info.Repositories)
	}
	if got := len(info.Repositories[0].Snapshots); got != 3 {
		t.Fatalf("snapshots %d, want 3", got)
	}
	if info.ChunkPacks != 3 {
		t.Fatalf("chunk packs %d, want 3", info.ChunkPacks)
	}
}

// TestPruneKeepsTheNewestAndDropsTheRest is the acceptance test for the growth the review
// measured: four pulls left four cumulative packs behind, and only the newest two are worth
// keeping.
func TestPruneKeepsTheNewestAndDropsTheRest(t *testing.T) {
	f := newFixture(t, 5)
	result, err := cache.Prune(f.root, 2, false)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	// keep=2 retains the newest two snapshots below the state record (3, 4) plus
	// the record's own (5, which sits at the guard).
	if got := result.Kept[f.id]; len(got) != 3 || got[0] != 3 || got[1] != 4 || got[2] != 5 {
		t.Fatalf("kept %v, want sequences 3, 4 and 5", got)
	}
	if result.Bytes == 0 {
		t.Fatal("prune reported zero bytes removed, so the accounting is wrong")
	}
	if got := packNames(t, f.root); len(got) != 3 {
		t.Fatalf("chunk packs left %v, want the three the retained snapshots reference", got)
	}
	entries, err := os.ReadDir(filepath.Join(fetch.RepoDir(f.root, f.id), "snapshots"))
	if err != nil {
		t.Fatalf("read snapshots: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("%d snapshot files left, want 3", len(entries))
	}
}

// TestDryRunChangesNothing proves --dry-run is safe to run on a cache someone depends on.
func TestDryRunChangesNothing(t *testing.T) {
	f := newFixture(t, 4)
	before, err := cache.Describe(f.root)
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	result, err := cache.Prune(f.root, 1, true)
	if err != nil {
		t.Fatalf("Prune dry run: %v", err)
	}
	if len(result.Removals) == 0 {
		t.Fatal("dry run reported nothing to remove, so it proves nothing")
	}
	after, err := cache.Describe(f.root)
	if err != nil {
		t.Fatalf("Describe after dry run: %v", err)
	}
	if len(after.Repositories[0].Snapshots) != len(before.Repositories[0].Snapshots) {
		t.Fatal("dry run removed snapshots")
	}
	if after.ChunkPacks != before.ChunkPacks {
		t.Fatal("dry run removed chunk packs")
	}
}

// TestPruneKeepsSnapshotsTheRecordCannotExplain is the disagreement case: a snapshot on
// disk that outranks the state record means the record and the disk disagree, and pruning
// is not the place to resolve that — everything at or above the record survives whatever
// --keep says.
func TestPruneKeepsSnapshotsTheRecordCannotExplain(t *testing.T) {
	f := newFixture(t, 5)
	dir := fetch.RepoDir(f.root, f.id)
	// A sequence-6 snapshot on disk while the record still says 5: a fetch crashed
	// between persisting the snapshot and saving the record.
	document := snapshot.Snapshot{
		Format:       snapshot.Format,
		Repository:   f.id,
		Sequence:     6,
		ObjectFormat: "sha1",
		Head:         snapshot.Head{OID: strings.Repeat("d", 40), Ref: "refs/heads/main"},
		Refs:         map[string]string{"refs/heads/main": strings.Repeat("d", 40)},
		Artifacts: []snapshot.Artifact{{
			Kind:     "chunk",
			Role:     "chunk",
			InfoHash: strings.Repeat("e", 40),
			SHA256:   fmt.Sprintf("%064d", 6),
			Size:     1024,
		}},
		PublishedAt: "2026-11-28T00:00:00Z",
	}
	data, err := document.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshots", "6.json"), data, 0o600); err != nil {
		t.Fatalf("write snapshot 6: %v", err)
	}
	result, err := cache.Prune(f.root, 1, false)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	for _, gone := range []int64{1, 2, 3} {
		if _, err := os.Stat(filepath.Join(dir, "snapshots", fmt.Sprintf("%d.json", gone))); !os.IsNotExist(err) {
			t.Fatalf("snapshot %d survived a prune below the guard", gone)
		}
	}
	for _, kept := range []int64{4, 5, 6} {
		if _, err := os.Stat(filepath.Join(dir, "snapshots", fmt.Sprintf("%d.json", kept))); err != nil {
			t.Fatalf("snapshot %d was removed although the record cannot explain it away: %v", kept, err)
		}
	}
	if got := result.Kept[f.id]; len(got) != 3 || got[0] != 4 || got[1] != 5 || got[2] != 6 {
		t.Fatalf("kept %v, want sequences 4, 5 and 6", got)
	}
}

// TestPruneWithoutAStateRecordRemovesNothing is the same principle from the other side: no
// record means nothing is explained, so nothing qualifies for removal.
func TestPruneWithoutAStateRecordRemovesNothing(t *testing.T) {
	f := newFixture(t, 4)
	dir := fetch.RepoDir(f.root, f.id)
	if err := os.Remove(filepath.Join(dir, state.ClientFile)); err != nil {
		t.Fatalf("remove state record: %v", err)
	}
	result, err := cache.Prune(f.root, 1, false)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(result.Removals) != 0 {
		t.Fatalf("a cache with no state record had %d files removed", len(result.Removals))
	}
	entries, err := os.ReadDir(filepath.Join(dir, "snapshots"))
	if err != nil {
		t.Fatalf("read snapshots: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("%d snapshot files left, want all 4", len(entries))
	}
}

// TestPruneKeepsTheRollbackGuard is the safety property that matters: pruning must not hand
// a peer the ability to replay an older sequence.
func TestPruneKeepsTheRollbackGuard(t *testing.T) {
	f := newFixture(t, 5)
	if _, err := cache.Prune(f.root, 1, false); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	dir := fetch.RepoDir(f.root, f.id)
	client, err := state.LoadClient(dir)
	if err != nil {
		t.Fatalf("the state record did not survive pruning: %v", err)
	}
	if client.Sequence != 5 {
		t.Fatalf("guard is at sequence %d, want 5", client.Sequence)
	}
	if err := client.CheckSequence(1, strings.Repeat("c", 64)); err == nil {
		t.Fatal("an older sequence is accepted after pruning, so the guard was weakened")
	}
}

// TestPruneKeepsReferencedPacksAcrossRepositories proves the shared store is not emptied on
// behalf of one repository: a pack another repository's snapshot references stays.
func TestPruneKeepsReferencedPacksAcrossRepositories(t *testing.T) {
	f := newFixture(t, 2)
	other, err := identity.RepoIDFromPayload([]byte(strings.Repeat("z", identity.IDPayloadSize)))
	if err != nil {
		t.Fatal(err)
	}
	otherDir := fetch.RepoDir(f.root, other)
	if err := os.MkdirAll(filepath.Join(otherDir, "snapshots"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// The second repository's snapshot references sequence 1's pack, the one the first
	// repository is about to drop.
	document := snapshot.Snapshot{
		Format:       snapshot.Format,
		Repository:   other,
		Sequence:     1,
		ObjectFormat: "sha1",
		Head:         snapshot.Head{OID: strings.Repeat("a", 40), Ref: "refs/heads/main"},
		Refs:         map[string]string{"refs/heads/main": strings.Repeat("a", 40)},
		Artifacts: []snapshot.Artifact{{
			Kind:     "chunk",
			Role:     "chunk",
			InfoHash: strings.Repeat("b", 40),
			SHA256:   fmt.Sprintf("%064d", 1),
			Size:     1024,
		}},
		PublishedAt: "2026-11-28T00:00:00Z",
	}
	data, err := document.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "snapshots", "1.json"), data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := cache.Prune(f.root, 1, false); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	shared := chunk.Name(fmt.Sprintf("%064d", 1))
	for _, name := range packNames(t, f.root) {
		if name == shared {
			return
		}
	}
	t.Fatalf("pack %s was removed although another repository's snapshot references it", shared)
}

// TestPruneRejectsKeepZero proves the bound cannot be set to "delete everything".
func TestPruneRejectsKeepZero(t *testing.T) {
	f := newFixture(t, 2)
	if _, err := cache.Prune(f.root, 0, false); err == nil {
		t.Fatal("Prune accepted --keep 0")
	}
}

// TestDescribeRejectsANonCache proves a wrong path is an error, not an empty report.
func TestDescribeRejectsANonCache(t *testing.T) {
	if _, err := cache.Describe(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("Describe accepted a path that holds no cache")
	}
}
