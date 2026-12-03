// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	// Sequence 1 proves the pointer; the clone below resolves by name, so the
	// signed DHT item has to be there too.
	waitForItem(t, relay.Addr(), h.pubKey, 1)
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
	// Sequence 1 proves the pointer; the clone below resolves by name, so the
	// signed DHT item has to be there too.
	waitForItem(t, relay.Addr(), h.pubKey, 1)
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

// magnetHashRegexp pulls the snapshot info-hash out of a publisher's output,
// which prints the link the publication is shared by.
var magnetHashRegexp = regexp.MustCompile(`magnet magnet:\?xt=urn:btih:([0-9a-f]{40})`)

// TestE2EPeerlessMagnetClonesThroughDHT is #32's acceptance test: a consumer
// holding only `magnet:?xt=urn:btih:<hash>` — no x.pe, no pointer, no
// repository ID — clones through a real DHT, because the publisher announces
// every torrent it holds and discovery answers per info-hash. The snapshot is
// fetched over BEP-9 and the chunks the same way, all without a single explicit
// peer address.
func TestE2EPeerlessMagnetClonesThroughDHT(t *testing.T) {
	h := newHarness(t)
	relay := dhtRelay(t)
	publisher := startProcess(t, envWith(h.gitEnv(), "GOT_DHT=on"), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--bootstrap", relay.Addr())
	if err := h.waitForSequence(1, 90*time.Second); err != nil {
		t.Fatalf("publish: %v\n%s", err, publisher.output())
	}
	// The share line is printed after the pointer is written but while discovery
	// is still starting up, so wait for the line instead of reading the buffer
	// once (the sequence alone does not prove the publisher has printed).
	if err := h.waitForLine(publisher, "magnet magnet:", 90*time.Second); err != nil {
		t.Fatalf("publisher never printed the magnet link: %v\n%s", err, publisher.output())
	}
	match := magnetHashRegexp.FindStringSubmatch(publisher.output())
	if match == nil {
		t.Fatalf("publisher output carries no magnet info-hash:\n%s", publisher.output())
	}
	link := "magnet:?xt=urn:btih:" + match[1]
	wantHead := strings.TrimSpace(h.mustGit(h.repoDir, "rev-parse", "HEAD"))

	cloneDir := filepath.Join(h.root, "peerless-clone")
	if out, err := h.gitWithEnv(h.dhtEnv(relay.Addr()), h.root, "clone", "got::"+link, cloneDir); err != nil {
		t.Fatalf("git clone got::%s: %v\n%s\npublisher:\n%s", link, err, out, publisher.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("peer-less magnet clone is missing README.md: %v", err)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("peer-less magnet clone HEAD = %s, want %s", head, wantHead)
	}

	// The same claim through the CLI's own clone, which wires discovery through
	// its flags instead of the helper's environment.
	cliCloneDir := filepath.Join(h.root, "peerless-cli-clone")
	clone := startProcess(t, h.dhtEnv(relay.Addr()), filepath.Join(binaries, "got"),
		"clone", "--bootstrap", relay.Addr(), link, cliCloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone %s: %v\n%s", link, err, clone.output())
	}
	if head := strings.TrimSpace(h.mustGit(cliCloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("peer-less CLI clone HEAD = %s, want %s", head, wantHead)
	}
}

// TestE2EPeerlessMagnetWithDiscoveryOffNamesTheRemedy is the loud half of the
// rule: a peer-less link with the DHT off is refused with the way out, by the
// helper and by the CLI alike, instead of stalling on peers that cannot arrive.
func TestE2EPeerlessMagnetWithDiscoveryOffNamesTheRemedy(t *testing.T) {
	h := newHarness(t)
	offline := envWith(h.gitEnv(), "GOT_DHT=off")
	link := "magnet:?xt=urn:btih:" + strings.Repeat("a", 40)
	if out, err := h.gitWithEnv(offline, h.root, "clone", "got::"+link,
		filepath.Join(h.root, "peerless-offline")); err == nil {
		t.Fatalf("git clone of a peer-less magnet with the DHT off succeeded:\n%s", out)
	} else if !strings.Contains(out, "GOT_DHT") {
		t.Fatalf("helper refusal does not name the remedy:\n%s", out)
	}
	clone := startProcess(t, offline, filepath.Join(binaries, "got"),
		"clone", link, filepath.Join(h.root, "peerless-offline-cli"))
	if err := clone.wait(); err == nil {
		t.Fatalf("got clone of a peer-less magnet with the DHT off succeeded:\n%s", clone.output())
	}
	if out := clone.output(); !strings.Contains(out, "GOT_DHT") {
		t.Fatalf("CLI refusal does not name the remedy:\n%s", out)
	}
}
