// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
)

// dhtRelay starts the DHT node a private swarm bootstraps from. It is a
// discovery node only: it stores the mutable item and peer announcements, and
// never carries content.
func dhtRelay(t *testing.T) *dhtx.Node {
	t.Helper()
	node, err := dhtx.New(dhtx.Config{})
	if err != nil {
		t.Fatalf("start dht relay: %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	return node
}

// dhtEnv is the environment a consumer needs to find a repository by name: a
// bootstrap node and a cache root. No pointer, no magnet, no peer address.
func (h *harness) dhtEnv(relay string) []string {
	return envWith(h.gitEnv(), "GOT_DHT_BOOTSTRAP="+relay, "GOT_DHT=on")
}

// TestE2EDHTNameOnlyClone is the M7 acceptance test (§9.10 criterion 1): a
// consumer holding only `got1…` clones the repository through a real DHT, with
// no pointer file, no magnet link and no explicit peer.
func TestE2EDHTNameOnlyClone(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	publisher := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("publish: %v\n%s", err, publisher.output())
	}
	wantHead := strings.TrimSpace(h.mustGit(h.repoDir, "rev-parse", "HEAD"))

	cloneDir := filepath.Join(h.root, "dht-clone")
	if out, err := h.gitWithEnv(h.dhtEnv(relay.Addr()), h.root, "clone", "got::"+h.pubKey, cloneDir); err != nil {
		t.Fatalf("git clone got::%s: %v\n%s\npublisher:\n%s", h.pubKey, err, out, publisher.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("name-only clone is missing README.md: %v", err)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("clone HEAD = %s, want %s", head, wantHead)
	}

	resolve := startProcess(t, h.dhtEnv(relay.Addr()), filepath.Join(binaries, "got"),
		"resolve", "--id", h.pubKey, "--bootstrap", relay.Addr())
	if err := resolve.wait(); err != nil {
		t.Fatalf("got resolve --id: %v\n%s", err, resolve.output())
	}
	out := resolve.output()
	if !strings.Contains(out, "sequence 1") || !strings.Contains(out, "cached false") {
		t.Fatalf("got resolve --id output:\n%s", out)
	}
	if !strings.Contains(out, h.pubKey) || !strings.Contains(out, wantHead) {
		t.Fatalf("got resolve --id does not describe the resolved snapshot:\n%s", out)
	}
}

// TestE2EDHTNameOnlyCLIClone covers the shortest form of the same claim:
// `got clone got1… DIR`, with discovery configured and nothing else given.
func TestE2EDHTNameOnlyCLIClone(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	publisher := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("publish: %v\n%s", err, publisher.output())
	}
	wantHead := strings.TrimSpace(h.mustGit(h.repoDir, "rev-parse", "HEAD"))
	cloneDir := filepath.Join(h.root, "positional-clone")
	clone := startProcess(t, h.dhtEnv(relay.Addr()), filepath.Join(binaries, "got"),
		"clone", "--bootstrap", relay.Addr(), h.pubKey, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone %s: %v\n%s", h.pubKey, err, clone.output())
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("name-only CLI clone HEAD = %s, want %s", head, wantHead)
	}
}

// TestE2EDHTOfflineNamesTheRemedy covers §9.7 and §9.10 criterion 8: with
// discovery switched off the failure is bounded, explicit, and names the way out.
func TestE2EDHTOfflineNamesTheRemedy(t *testing.T) {
	h := newHarness(t)
	offline := envWith(h.gitEnv(), "GOT_DHT=off")
	resolve := startProcess(t, offline, filepath.Join(binaries, "got"), "resolve", "--id", h.pubKey)
	err := resolve.wait()
	if err == nil {
		t.Fatalf("got resolve --id succeeded with discovery off:\n%s", resolve.output())
	}
	out := resolve.output()
	if !strings.Contains(out, "GOT_DHT") || !strings.Contains(out, "magnet") {
		t.Fatalf("offline failure does not name the remedy:\n%s", out)
	}

	// --offline is the same switch on the command line, and it never dials. Discovery is
	// enabled here so the flag, not the environment, is what refuses.
	flagOffline := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"resolve", "--id", h.pubKey, "--offline")
	if err := flagOffline.wait(); err == nil {
		t.Fatalf("got resolve --offline succeeded:\n%s", flagOffline.output())
	}
	if !strings.Contains(flagOffline.output(), "offline") {
		t.Fatalf("--offline failure does not name the switch:\n%s", flagOffline.output())
	}

	// The helper must refuse the same way, not hang or silently succeed.
	if out, err := h.gitWithEnv(offline, h.root, "clone", "got::"+h.pubKey, filepath.Join(h.root, "offline-clone")); err == nil {
		t.Fatalf("git clone got:: with GOT_DHT=off succeeded:\n%s", out)
	} else if !strings.Contains(out, "GOT_DHT") {
		t.Fatalf("helper failure does not name GOT_DHT:\n%s", out)
	}
}

// gitWithEnv runs git with an explicit environment.
func (h *harness) gitWithEnv(env []string, dir string, args ...string) (string, error) {
	h.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}
