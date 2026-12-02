// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/transfer"
)

// engineTools builds the shipped got and git-remote-got binaries once for the
// whole test binary, the way the e2e harness does. The acceptance test below
// runs the real consumer CLI against an engine-seeded publication, which is
// the loopback BitTorrent+Git gate the daemon must clear before anything
// auto-starts (plan/daemon.md §11, M21).
var engineTools = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "got-transfer-bin-*")
	if err != nil {
		return "", err
	}
	for _, cmd := range []string{"got", "git-remote-got"} {
		// Windows executables need their .exe suffix at build time and at
		// exec time; unix names stay unsuffixed.
		name := cmd
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		build := exec.Command("go", "build", "-o", filepath.Join(dir, name), "./cmd/"+cmd)
		build.Dir = "../.."
		if out, err := build.CombinedOutput(); err != nil {
			_ = os.RemoveAll(dir)
			return "", errors.New(strings.TrimSpace(string(out)) + ": " + err.Error())
		}
	}
	return dir, nil
})

// TestEngineServesGotCloneOverLoopback is the M21 acceptance test: a real
// publication whose only seeder is the transfer engine serves a real `got
// clone` through canonical git. The direct-mode seeder publish starts is
// stopped first, so every byte the clone receives comes from the engine
// seeding the publisher's staged artifacts in place from <git-dir>/got/data.
func TestEngineServesGotCloneOverLoopback(t *testing.T) {
	tools, err := engineTools()
	if err != nil {
		t.Fatalf("build got binaries: %v", err)
	}
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// A real repository with several commits and a nested file, so the clone
	// exercises chunked transfer and a real checkout.
	repoDir := filepath.Join(root, "source")
	gittest.InitWorktree(t, repoDir, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, repoDir, "rev-parse", "--absolute-git-dir"))
	if _, err := publish.Init(gitDir); err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	gittest.Commit(t, repoDir, "hello.txt", "hello\n", "first")
	gittest.Commit(t, repoDir, "docs/deep/nested.txt", strings.Repeat("nested bytes\n", 30), "second")
	head := gittest.Head(t, repoDir)

	pointer := filepath.Join(root, "pointer.json")
	result := publishForEngine(t, ctx, repoDir, pointer, root)

	// The engine seeds every staged artifact in place: chunks and the signed
	// snapshot document, exactly what a daemon owns when it seeds a known
	// repository. Direct mode steps aside first: the engine is the swarm.
	result.Seeder.Close()
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	engine := seedPublication(t, ctx, root, dataDir, result)
	defer func() { _ = engine.Close() }()

	consumerClonesPointer(t, tools, root, pointer, engine.Addrs(), cloneDir(root))
	// Release what the consumer fetched before the TempDir removal runs
	// (cleanups run last-registered-first): an antivirus that scanned the
	// fresh packs must not turn the cleanup into a second failure.
	t.Cleanup(func() { releaseConsumerCache(t, filepath.Join(root, "consumer-cache")) })
	if got := strings.TrimSpace(gittest.Git(t, cloneDir(root), "rev-parse", "HEAD")); got != head {
		t.Fatalf("clone HEAD = %s, want %s", got, head)
	}
	data, err := os.ReadFile(filepath.Join(cloneDir(root), "docs", "deep", "nested.txt"))
	if err != nil || string(data) != strings.Repeat("nested bytes\n", 30) {
		t.Fatalf("the clone did not check out nested.txt correctly (read err %v)", err)
	}
}

// cloneDir is where the consumer checks the publication out.
func cloneDir(root string) string { return filepath.Join(root, "clone") }

// releaseConsumerCache deletes the consumer's fetched cache before the
// test's TempDir removal: fsx.Remove rides out the seconds an antivirus or
// search indexer can still hold freshly written packs on Windows, and the
// removal then has nothing left to trip over. A pack that genuinely cannot
// be released is left in place, so the TempDir removal still fails and
// surfaces the leak.
func releaseConsumerCache(t *testing.T, cacheRoot string) {
	t.Helper()
	chunks := filepath.Join(cacheRoot, "chunks")
	entries, err := os.ReadDir(chunks)
	if err != nil {
		return // nothing fetched: nothing to release
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if err := fsx.Remove(filepath.Join(chunks, entry.Name())); err != nil {
			t.Logf("consumer cache file %s still held: %v", entry.Name(), err)
		}
	}
}

// publishForEngine publishes the current repository state with a pinned
// timestamp.
func publishForEngine(t *testing.T, ctx context.Context, repoDir, pointer, root string) *publish.Result {
	t.Helper()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    repoDir,
		PointerPath: pointer,
		TorrentPath: filepath.Join(root, "publication.torrent"),
		Now:         func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	return result
}

// seedPublication starts an engine and seeds every staged artifact in place
// from dataDir.
func seedPublication(t *testing.T, ctx context.Context, root, dataDir string, result *publish.Result) *transfer.Engine {
	t.Helper()
	engine, err := transfer.New(transfer.Config{
		DataDir:    filepath.Join(root, "engine"),
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("transfer.New: %v", err)
	}
	for _, desc := range result.Chunks {
		if _, err := engine.Seed(ctx, dataDir, desc.Metainfo); err != nil {
			t.Fatalf("engine.Seed chunk %s: %v", desc.Name, err)
		}
	}
	if _, err := engine.Seed(ctx, dataDir, result.SnapshotArtifact.Metainfo); err != nil {
		t.Fatalf("engine.Seed snapshot: %v", err)
	}
	return engine
}

// consumerClonesPointer runs the real consumer CLI with only the engine's
// addresses as peers.
func consumerClonesPointer(t *testing.T, tools, root, pointer string, addrs []string, cloneDir string) {
	t.Helper()
	env := append(os.Environ(),
		"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GOT_CACHE="+filepath.Join(root, "consumer-cache"),
		"GOT_DHT=off",
		// This test is the direct loopback gate: the engine is the only
		// seeder, so the consumer must not hand the fetched cache to a
		// daemon for persistent seeding. Under the default auto policy
		// `got clone` registers its cache root with the per-user daemon
		// (starting one if none runs), and that daemon keeps the fetched
		// chunk pack open for seeding after the clone — past the test's
		// TempDir removal, which Windows cannot do while the file is open.
		"GOT_NO_DAEMON=1",
		"GOT_PEERS="+strings.Join(addrs, ","),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
		// The git child of `got clone` must not inherit runner config: Git for
		// Windows ships core.autocrlf=true, which rewrites checked-out bytes.
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
	)
	// On Windows the built binary carries a .exe suffix; the tools dir is
	// prepended to PATH either way so git can find git-remote-got there.
	gotBin := filepath.Join(tools, "got")
	if runtime.GOOS == "windows" {
		gotBin += ".exe"
	}
	clone := exec.Command(gotBin, "clone", "--pointer", pointer, cloneDir)
	clone.Dir = root
	clone.Env = env
	if out, err := clone.CombinedOutput(); err != nil {
		t.Fatalf("got clone from an engine-seeded publication: %v\n%s", err, out)
	}
}
