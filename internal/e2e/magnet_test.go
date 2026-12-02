// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// magnetFrom runs `got publish` in a subprocess and returns the magnet link it
// printed, which is the only thing a consumer is supposed to need.
func (h *harness) magnetFrom(t *testing.T, publisher *process) string {
	t.Helper()
	if err := h.waitForLine(publisher, "magnet magnet:", 90*time.Second); err != nil {
		t.Fatalf("publish did not print a magnet link: %v\n%s", err, publisher.output())
	}
	for _, line := range strings.Split(publisher.output(), "\n") {
		if strings.HasPrefix(line, "magnet magnet:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "magnet "))
		}
	}
	t.Fatalf("no magnet line in publish output:\n%s", publisher.output())
	return ""
}

// TestE2EMagnetClone is the M10 acceptance test: `got publish` prints a magnet
// link, a consumer resolves it over loopback with nothing but that link (BEP-9
// metadata from the x.pe hints), verifies the signature, downloads the bundle,
// and canonical git clones and fsck-checks the result.
func TestE2EMagnetClone(t *testing.T) {
	h := newHarness(t)
	publisher := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer)
	link := h.magnetFrom(t, publisher)
	if err := magnetRoundTrip(t, link); err != nil {
		t.Fatalf("publish printed an unusable magnet: %v", err)
	}

	// No pointer file is given to the client: the link is the only input.
	cloneDir := filepath.Join(h.root, "magnet-clone")
	clone := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "clone", "--magnet", link, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("got clone --magnet: %v\n%s", err, clone.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("magnet clone did not check out README.md: %v", err)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD"))
	if head == "" {
		t.Fatal("magnet clone has no HEAD")
	}
	if status := h.mustGit(cloneDir, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("magnet clone is dirty:\n%s", status)
	}

	// The same link must resolve to a verified snapshot without downloading.
	//
	// A magnet pins one publication, so the copy this clone just verified holds the exact
	// bytes the link names: the resolver takes it from the cache and reports
	// `cached true`. That is provenance, not freshness — there is nothing newer behind an
	// immutable link — and it is why re-resolving a link a second time costs nothing.
	resolve := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "resolve", "--magnet", link)
	if err := resolve.wait(); err != nil {
		t.Fatalf("got resolve --magnet: %v\n%s", err, resolve.output())
	}
	out := resolve.output()
	if !strings.Contains(out, "sequence 1") || !strings.Contains(out, "cached true") {
		t.Fatalf("got resolve --magnet output:\n%s", out)
	}
	if !strings.Contains(out, head) || !strings.Contains(out, "refs/heads/main") {
		t.Fatalf("got resolve --magnet output does not describe the cloned head:\n%s", out)
	}
}

// TestE2EMagnetRemoteURL drives the helper exactly the way a user would, with
// the magnet embedded in the remote URL instead of passed through `got clone`.
func TestE2EMagnetRemoteURL(t *testing.T) {
	h := newHarness(t)
	published := h.publish()
	link := published.Magnet

	cloneDir := filepath.Join(h.root, "raw-clone")
	if out, err := h.git(h.root, "clone", "got::"+link, cloneDir); err != nil {
		t.Fatalf("git clone got::magnet: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "README.md")); err != nil {
		t.Fatalf("clone is missing README.md: %v", err)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != published.Snapshot.Head.OID {
		t.Fatalf("clone HEAD = %s, want %s", head, published.Snapshot.Head.OID)
	}

	// The CLI flags accept the prefixed form too, so the same string works
	// everywhere a locator is taken.
	prefixed := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"resolve", "--magnet", "got::"+link, "--timeout", "30s")
	if err := prefixed.wait(); err != nil {
		t.Fatalf("got resolve --magnet got::...: %v\n%s", err, prefixed.output())
	}
	if !strings.Contains(prefixed.output(), "sequence 1") {
		t.Fatalf("got resolve --magnet got::... output:\n%s", prefixed.output())
	}
}

// magnetRoundTrip proves the printed link parses and names the snapshot torrent
// the publisher staged.
func magnetRoundTrip(t *testing.T, link string) error {
	t.Helper()
	parsed, err := magnet.Parse(link)
	if err != nil {
		return err
	}
	if len(parsed.Peers) == 0 {
		t.Fatalf("magnet has no peer hints: %s", link)
	}
	if parsed.Name != "" {
		if _, _, err := magnet.SplitSnapshotName(parsed.Name); err != nil {
			return err
		}
	}
	return nil
}

// TestE2EMagnetResolveFromCache proves a link that was resolved once keeps
// describing the verified snapshot when the publisher is gone, and says so.
func TestE2EMagnetResolveFromCache(t *testing.T) {
	h := newHarness(t)
	publisher := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", h.pointer)
	link := h.magnetFrom(t, publisher)

	first := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "resolve", "--magnet", link)
	if err := first.wait(); err != nil {
		t.Fatalf("got resolve --magnet: %v\n%s", err, first.output())
	}
	if !strings.Contains(first.output(), "cached false") {
		t.Fatalf("first resolve was not live:\n%s", first.output())
	}

	// Stop the publisher, then resolve again with the same cache.
	if err := publisher.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("stop publisher: %v", err)
	}
	if err := publisher.wait(); err != nil {
		t.Logf("publisher exited with %v (expected after interrupt)", err)
	}
	second := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"resolve", "--magnet", link, "--timeout", "5s")
	if err := second.wait(); err != nil {
		t.Fatalf("offline resolve: %v\n%s", err, second.output())
	}
	out := second.output()
	if !strings.Contains(out, "cached true") {
		t.Fatalf("offline resolve did not report a cached snapshot:\n%s", out)
	}
	if !strings.Contains(out, "sequence 1") {
		t.Fatalf("offline resolve lost the sequence:\n%s", out)
	}
}

// TestE2EMagnetRejectsForgedSnapshot serves a snapshot document whose signature
// does not verify behind a perfectly valid magnet: the client must refuse it.
func TestE2EMagnetRejectsForgedSnapshot(t *testing.T) {
	h := newHarness(t)
	published := h.publish()

	content, err := forgedSnapshotBytes(published.Snapshot)
	if err != nil {
		t.Fatalf("encode forged snapshot: %v", err)
	}
	name := magnet.SnapshotName(published.Repository, published.Sequence)
	forged := h.stageAndSeed(t, content, name)

	link, err := magnet.New(forged.InfoHash, forged.Name, forged.Size, forged.Seeder.Addrs(), nil)
	if err != nil {
		t.Fatalf("build hostile magnet: %v", err)
	}
	resolve := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"resolve", "--magnet", link.String(), "--timeout", "30s")
	err = resolve.wait()
	if err == nil {
		t.Fatalf("resolve accepted a forged snapshot:\n%s", resolve.output())
	}
	if !strings.Contains(resolve.output(), snapshot.ErrBadSignature.Error()) {
		t.Fatalf("resolve failed without naming the signature problem:\n%s", resolve.output())
	}
}

// forgedSnapshotBytes re-encodes a real snapshot with a corrupted signature: it
// still parses and is structurally valid, so only the signature check can catch
// it. That is precisely the attack a hostile magnet enables.
func forgedSnapshotBytes(original *snapshot.Snapshot) ([]byte, error) {
	signature, err := base64.StdEncoding.DecodeString(original.Signature)
	if err != nil {
		return nil, err
	}
	if len(signature) == 0 {
		return nil, errors.New("snapshot has no signature to corrupt")
	}
	signature[len(signature)-1] ^= 0xff
	forged := *original
	forged.Signature = base64.StdEncoding.EncodeToString(signature)
	return forged.Encode()
}

// stagedTorrent is content the test published by hand, plus its seeder.
type stagedTorrent struct {
	artifact.Descriptor
	Seeder *torrentx.Seeder
}

// stageAndSeed ingests content as a snapshot-shaped torrent and seeds it.
func (h *harness) stageAndSeed(t *testing.T, content []byte, name string) stagedTorrent {
	t.Helper()
	srcDir := filepath.Join(h.root, "forged-src")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatalf("create forged source dir: %v", err)
	}
	src := filepath.Join(srcDir, name)
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatalf("write forged snapshot: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(h.root, "forged-stage"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(src, name)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	seeder, err := torrentx.Seed(ctx, staging.Path(), "127.0.0.1:0", desc.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)
	return stagedTorrent{Descriptor: desc, Seeder: seeder}
}

// TestE2EMagnetRejectsHostileLinks proves the strict parser is what a user hits,
// not an internal nicety: every rejected form exits non-zero with the reason.
func TestE2EMagnetRejectsHostileLinks(t *testing.T) {
	h := newHarness(t)
	h.publish()
	head := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "HEAD"))
	cases := []struct {
		name string
		uri  string
		want string
	}{
		{name: "v2 magnet", uri: "magnet:?xt=urn:btmh:1220" + head + "&x.pe=127.0.0.1:1", want: "not a"},
		// tr= stopped being a refusal the moment trackers arrived
		// (plan/tracker.md gate 5): the hint is a carrier now, covered end to
		// end by TestE2ETrackerMagnet. Every other unknown parameter keeps
		// its exact refusal.
		{name: "webseed hint", uri: "magnet:?xt=urn:btih:" + head + "&ws=http://w.example/f&x.pe=127.0.0.1:1",
			want: "not supported in magnet v1"},
		{name: "no peers", uri: "magnet:?xt=urn:btih:" + head, want: "discovery is off"},
		{name: "wildcard peer", uri: "magnet:?xt=urn:btih:" + head + "&x.pe=0.0.0.0:6881", want: "not dialable"},
		{name: "short hash", uri: "magnet:?xt=urn:btih:abc&x.pe=127.0.0.1:1", want: "want 40 hex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolve := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "resolve", "--magnet", tc.uri)
			if err := resolve.wait(); err == nil {
				t.Fatalf("resolve accepted a hostile magnet:\n%s", resolve.output())
			}
			if !strings.Contains(resolve.output(), tc.want) {
				t.Fatalf("resolve error does not mention %q:\n%s", tc.want, resolve.output())
			}
			clone := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), "clone", "--magnet", tc.uri,
				filepath.Join(h.root, "hostile-clone"))
			if err := clone.wait(); err == nil {
				t.Fatalf("clone accepted a hostile magnet:\n%s", clone.output())
			}
		})
	}
}

// waitForLine waits until the process has printed a line with the given prefix.
func (h *harness) waitForLine(p *process, prefix string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(p.output(), "\n") {
			if strings.HasPrefix(line, prefix) {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return os.ErrDeadlineExceeded
}
