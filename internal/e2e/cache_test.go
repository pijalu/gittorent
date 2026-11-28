// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
)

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
