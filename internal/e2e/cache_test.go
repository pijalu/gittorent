// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/got/internal/gittest"
	"github.com/pijalu/got/internal/publish"
)

// TestE2ECachePruneCoordinatesWithRunningDaemon is #38's CLI regression:
// pruning a cache the daemon serves must remove the daemon's stale seeds as
// well as the files, without disturbing the retained publication. The old CLI
// bypassed PruneCacheLocal, deleted a pack after the daemon had uploaded it,
// and left the same torrent count advertising bytes that no longer existed.
func TestE2ECachePruneCoordinatesWithRunningDaemon(t *testing.T) {
	if testing.Short() {
		t.Skip("daemon prune E2E starts real subprocesses")
	}
	h := newHarness(t)
	pointers := populateDaemonPruneCache(t, h)
	d := startDaemon(t, filepath.Join(binaries, "got"), filepath.Join(h.root, "daemon-state"),
		"GOT_CACHE="+h.cache)
	if out, err := d.runGot("daemon", "repo", "add", h.cache); err != nil {
		t.Fatalf("register daemon cache: %v\n%s", err, out)
	}
	port := waitForLiveSeed(t, d)
	before := daemonPruneStatistics(t, d)
	if before.Torrents == 0 {
		t.Fatalf("daemon is not serving the populated cache: %+v", before)
	}

	// Touch the old pack through the daemon before pruning it. This is the
	// observed #38 setup: the engine has actually uploaded the bytes prune is
	// about to remove, rather than merely mounting an unread descriptor.
	cloneDaemonPublication(t, h, port, pointers[0], "before-prune")
	if uploaded := daemonPruneStatistics(t, d); uploaded.VerifiedBytesUploaded == 0 {
		t.Fatalf("pre-prune clone did not download from the daemon: %+v", uploaded)
	}

	checkDaemonDryRun(t, d, h, before)
	after := checkDaemonRealPrune(t, d, h, before)
	if after.Torrents == 0 {
		t.Fatalf("prune did not resume the retained publication: before %+v, after %+v", before, after)
	}

	// The retained sequence must still be downloadable from that same daemon.
	// A fresh cache prevents success from coming from the pre-prune consumer.
	retained := cloneDaemonPublication(t, h, port, pointers[2], "after-prune")
	if head := strings.TrimSpace(h.mustGit(retained, "rev-parse", "HEAD")); head != h.result.Snapshot.Head.OID {
		t.Fatalf("retained clone HEAD = %s, want %s", head, h.result.Snapshot.Head.OID)
	}
	h.mustGit(retained, "fsck", "--strict", "--no-dangling", "--no-progress")
}

// populateDaemonPruneCache records all three pointers and fills one cache
// through real clone/pull commands. The third publication gives prune an old,
// unreferenced pack to remove while leaving a retained publication to clone.
func populateDaemonPruneCache(t *testing.T, h *harness) []string {
	t.Helper()
	cloneDir := filepath.Join(h.root, "cache-populating-clone")
	pointers := make([]string, 0, 3)
	for sequence := 1; sequence <= 3; sequence++ {
		if sequence > 1 {
			name := fmt.Sprintf("sequence-%d.txt", sequence)
			gittest.Commit(t, h.repoDir, name, name+"\n", fmt.Sprintf("publication %d", sequence))
		}
		published := h.publish()
		pointerPath := filepath.Join(h.root, fmt.Sprintf("pointer-%d.json", sequence))
		data, err := os.ReadFile(h.pointer)
		if err != nil {
			t.Fatalf("read pointer %d: %v", sequence, err)
		}
		if err := os.WriteFile(pointerPath, data, 0o600); err != nil {
			t.Fatalf("save pointer %d: %v", sequence, err)
		}
		pointers = append(pointers, pointerPath)

		var out string
		if sequence == 1 {
			out, err = runGot(t, gotOnlyEnv(h.cache), "clone", "--pointer", h.pointer, cloneDir)
		} else {
			out, err = runGot(t, gotOnlyEnv(h.cache), "pull", "--repo", cloneDir, "--pointer", h.pointer)
		}
		if err != nil {
			t.Fatalf("populate cache at sequence %d: %v\n%s", sequence, err, out)
		}
		published.Seeder.Close()
	}
	return pointers
}

func cloneDaemonPublication(t *testing.T, h *harness, port, pointerPath, name string) string {
	t.Helper()
	target := filepath.Join(h.root, name)
	out, err := runGot(t, gotOnlyEnv(filepath.Join(h.root, name+"-cache")),
		"clone", "--pointer", pointerPath, "--peer", "127.0.0.1:"+port, "--offline", target)
	if err != nil {
		t.Fatalf("clone %s from daemon: %v\n%s", name, err, out)
	}
	return target
}

func daemonPruneStatistics(t *testing.T, d *daemonProc) daemonStatisticsDoc {
	t.Helper()
	stats, err := daemonStatistics(t, d)
	if err != nil {
		t.Fatalf("daemon statistics: %v", err)
	}
	return stats
}

func checkDaemonDryRun(t *testing.T, d *daemonProc, h *harness, before daemonStatisticsDoc) {
	t.Helper()
	dry, err := d.runGot("cache", "prune", "--cache", h.cache, "--keep", "1", "--dry-run")
	if err != nil {
		t.Fatalf("daemon dry-run prune: %v\n%s", err, dry)
	}
	checkDaemonPruneReport(t, dry, h.pubKey)
	if after := daemonPruneStatistics(t, d); after.Torrents != before.Torrents {
		t.Fatalf("dry-run changed daemon seeds: before %+v, after %+v", before, after)
	}
}

func checkDaemonRealPrune(t *testing.T, d *daemonProc, h *harness, before daemonStatisticsDoc) daemonStatisticsDoc {
	t.Helper()
	pruned, err := d.runGot("cache", "prune", "--cache", h.cache, "--keep", "1")
	if err != nil {
		t.Fatalf("daemon-coordinated prune: %v\n%s", err, pruned)
	}
	checkDaemonPruneReport(t, pruned, h.pubKey)
	after := daemonPruneStatistics(t, d)
	if after.Torrents >= before.Torrents {
		t.Fatalf("daemon still advertises pruned artifacts: before %+v, after %+v\nprune output:\n%s", before, after, pruned)
	}
	return after
}

func checkDaemonPruneReport(t *testing.T, out, repository string) {
	t.Helper()
	if !strings.Contains(out, "chunk pack no retained snapshot references") || !strings.Contains(out, "kept "+repository) {
		t.Fatalf("prune lost the ordinary report:\n%s", out)
	}
}

// TestE2ECachePruneBoundsARealCache is the acceptance test for the growth the readiness
// review measured: publish, clone, publish again, pull, then prune and check that the cache
// shrank while the clone still works offline afterwards. With only the record's own pair of
// snapshots, prune removes nothing — everything is at or above the state record's sequence,
// and pruning never resolves a disagreement in prune's favour — so a third publication
// gives it something older than the guard to drop.
func TestE2ECachePruneBoundsARealCache(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	h.publish()
	cloneDir := filepath.Join(h.root, "prune-clone")
	if out, err := runGot(t, gotOnlyEnv(h.cache), "clone", "--pointer", h.pointer, cloneDir); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	gittest.Commit(t, h.repoDir, "two.txt", "two\n", "second commit")
	h.publish()
	if out, err := runGot(t, gotOnlyEnv(h.cache), "pull", "--repo", cloneDir, "--pointer", h.pointer); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}

	expectCacheInfo(t, h, "snapshots 2 1,2")
	// Both snapshots sit at or above the record: prune has nothing it may take. The
	// report always carries a "would remove N files" summary, so look for a per-file
	// removal line instead.
	if dry := cacheCommand(t, h, "prune", "--keep", "1", "--dry-run"); strings.Contains(dry, "superseded") {
		t.Fatalf("prune offered to remove snapshots the state record pins:\n%s", dry)
	}
	expectCacheInfo(t, h, "snapshots 2 1,2")

	gittest.Commit(t, h.repoDir, "three.txt", "three\n", "third commit")
	third := h.publish()
	if out, err := runGot(t, gotOnlyEnv(h.cache), "pull", "--repo", cloneDir, "--pointer", h.pointer); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	expectCacheInfo(t, h, "snapshots 3 1,2,3")

	expectDryRunChangesNothing(t, h, "snapshots 3 1,2,3")
	expectPrune(t, h, "1", "snapshots 2 2,3")
	expectOfflineStillWorks(t, h, cloneDir, third)
}

// cacheCommand runs one `got cache` subcommand against the harness cache.
func cacheCommand(t *testing.T, h *harness, args ...string) string {
	t.Helper()
	out, err := runGot(t, gotOnlyEnv(h.cache), append([]string{"cache"}, append(args, "--cache", h.cache)...)...)
	if err != nil {
		t.Fatalf("got cache %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// expectCacheInfo asserts what `got cache info` reports.
func expectCacheInfo(t *testing.T, h *harness, want string) string {
	t.Helper()
	out := cacheCommand(t, h, "info")
	if !strings.Contains(out, want) {
		t.Fatalf("cache info does not contain %q:\n%s", want, out)
	}
	return out
}

// expectDryRunChangesNothing proves --dry-run is safe: it reports removals and leaves every
// snapshot and pack in place.
func expectDryRunChangesNothing(t *testing.T, h *harness, wantInfo string) {
	t.Helper()
	dry := cacheCommand(t, h, "prune", "--keep", "1", "--dry-run")
	if !strings.Contains(dry, "would remove") {
		t.Fatalf("dry run reported nothing to do:\n%s", dry)
	}
	expectCacheInfo(t, h, wantInfo)
}

// expectPrune runs a real prune and asserts the report that follows.
func expectPrune(t *testing.T, h *harness, keep, want string) {
	t.Helper()
	pruned := cacheCommand(t, h, "prune", "--keep", keep)
	if !strings.Contains(pruned, "kept") {
		t.Fatalf("prune did not report what it kept:\n%s", pruned)
	}
	expectCacheInfo(t, h, want)
}

// expectOfflineStillWorks is the safety property in user terms: after pruning, the clone still
// answers from the cache with discovery off, and the cache still reports the sequence it
// verified (which is what refuses a replay; the ordering itself is covered by
// internal/cache.TestPruneKeepsTheRollbackGuard).
func expectOfflineStillWorks(t *testing.T, h *harness, cloneDir string, published *publish.Result) {
	t.Helper()
	out, err := runGot(t, gotOnlyEnv(h.cache), "pull", "--repo", cloneDir, "--offline")
	if err != nil {
		t.Fatalf("offline pull after prune: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Already up to date.") {
		t.Fatalf("offline pull after prune printed %q", out)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != published.Snapshot.Head.OID {
		t.Fatalf("HEAD is %s, want %s", head, published.Snapshot.Head.OID)
	}
	info := cacheCommand(t, h, "info")
	if !strings.Contains(info, "sequence "+strconv.FormatInt(published.Snapshot.Sequence, 10)) {
		t.Fatalf("the verified sequence is gone from the cache report after pruning:\n%s", info)
	}
}
