// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// ingestArtifactChecked adapts the single-value helper to test-fatal style.
func ingestArtifactChecked(t *testing.T, dir, name string, size int) error {
	t.Helper()
	ingestArtifact(t, dir, name, size)
	return nil
}

// TestCLIRepoCommands drives the real binary through the registry surface:
// start, add, list, show, rescan, remove, stop. It is the process-level proof
// of plan/daemon.md §3's CLI contract.
func TestCLIRepoCommands(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	gitDir := startDaemonWithPublisher(t, bin, root)
	// One stop-and-wait cleanup: the drain must finish before TempDir removal.
	stopDaemonFunc(t, root, func() {
		if out, err := runGot(t, bin, root, "daemon", "stop"); err != nil {
			t.Errorf("daemon stop: %v\n%s", err, out)
		}
	})

	// add: registers the source, seeding succeeds (artifact is on disk).
	out, err := runGot(t, bin, root, "daemon", "repo", "add", gitDir)
	if err != nil {
		t.Fatalf("repo add: %v\n%s", err, out)
	}
	if !strings.Contains(out, "registered got1") || !strings.Contains(out, "publisher") {
		t.Fatalf("repo add output %q, want a registered got1 publisher record", out)
	}

	// duplicate add: same record, still one repository.
	out, _ = runGot(t, bin, root, "daemon", "repo", "add", gitDir)
	if strings.Count(out, "registered got1") != 1 {
		t.Fatalf("duplicate add output %q, want exactly one registration line", out)
	}

	id := assertRepoListed(t, bin, root, gitDir)
	assertRepoShow(t, bin, root, id)
	assertRepoRescan(t, bin, root, id)
	assertRepoRemove(t, bin, root, id, gitDir)
}

// startDaemonWithPublisher builds a publisher with one artifact and starts
// the daemon that will serve it.
func startDaemonWithPublisher(t *testing.T, bin, root string) string {
	t.Helper()
	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ingestArtifact(t, dataDir, "demo.pack", 8192)
	out, err := runGot(t, bin, root, "daemon", "start")
	if err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	return gitDir
}

// assertRepoListed lists repositories, shows the publisher record by ID, and
// returns the ID for the remaining assertions.
func assertRepoListed(t *testing.T, bin, root, gitDir string) string {
	t.Helper()
	// The registry stores the canonical source (symlinks resolved), which on
	// Windows also expands 8.3 short names: the TempDir the test holds and
	// the listed path are the same directory spelled differently, so the
	// comparison must use the canonical form too.
	canonical, err := filepath.EvalSymlinks(gitDir)
	if err != nil {
		t.Fatalf("resolve %s: %v", gitDir, err)
	}
	out, err := runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil || !strings.Contains(out, canonical) {
		t.Fatalf("repo list: %v\n%s", err, out)
	}
	if !strings.HasPrefix(out, "got1") {
		t.Fatalf("repo list output %q does not start with an ID", out)
	}
	return strings.SplitN(out, "\t", 2)[0]
}

func assertRepoShow(t *testing.T, bin, root, id string) {
	t.Helper()
	out, err := runGot(t, bin, root, "daemon", "repo", "show", id)
	if err != nil || !strings.Contains(out, "kind:     publisher") {
		t.Fatalf("repo show: %v\n%s", err, out)
	}
}

func assertRepoRescan(t *testing.T, bin, root, id string) {
	t.Helper()
	out, err := runGot(t, bin, root, "daemon", "repo", "rescan", id)
	if err != nil || !strings.Contains(out, "rescan complete") {
		t.Fatalf("repo rescan: %v\n%s", err, out)
	}
}

// assertRepoRemove unregisters the record and proves the repository's data
// survived.
func assertRepoRemove(t *testing.T, bin, root, id, gitDir string) {
	t.Helper()
	out, err := runGot(t, bin, root, "daemon", "repo", "remove", id)
	if err != nil || !strings.Contains(out, "unregistered") {
		t.Fatalf("repo remove: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "got", "data")); err != nil {
		t.Fatalf("repo remove deleted publisher data: %v", err)
	}
	out, _ = runGot(t, bin, root, "daemon", "repo", "list")
	if strings.Contains(out, id) {
		t.Fatalf("repo list still shows %s after remove:\n%s", id, out)
	}
}

// TestCLIRepoAddCacheRoot registers a cache root holding a pulled artifact.
func TestCLIRepoAddCacheRoot(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	cacheRoot := filepath.Join(root, "cache")
	// A pulled artifact sits in the cache before registration.
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cacheRoot, "repos", "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ingestArtifactChecked(t, fetch.ChunkDir(cacheRoot), "pulled.pack", 4096); err != nil {
		t.Fatal(err)
	}

	out, err := runGot(t, bin, root, "daemon", "start")
	if err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	// One stop-and-wait cleanup: the drain must finish before TempDir removal.
	stopDaemonFunc(t, root, func() {
		if out, err := runGot(t, bin, root, "daemon", "stop"); err != nil {
			t.Errorf("daemon stop: %v\n%s", err, out)
		}
	})

	out, err = runGot(t, bin, root, "daemon", "repo", "add", cacheRoot)
	if err != nil || !strings.Contains(out, "cache-") {
		t.Fatalf("repo add cache root: %v\n%s", err, out)
	}

	// statistics: the daemon serves the pulled artifact it now owns.
	out, err = runGot(t, bin, root, "daemon", "statistics")
	if err != nil {
		t.Fatalf("statistics: %v\n%s", err, out)
	}
	if !strings.Contains(out, "torrents 1") {
		t.Fatalf("statistics %q, want torrents 1 after registering the cache root", out)
	}
}
