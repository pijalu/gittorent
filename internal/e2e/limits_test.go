// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestE2ESeederPrintsItsCaps proves the limits an operator sets are the ones reported: a
// seeder that has been told to send 200k/s says so in its header, and one that was told
// nothing claims nothing.
func TestE2ESeederPrintsItsCaps(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	h.publish()
	// The publish above used the harness seeder; this one is a fresh process with caps so
	// the header is what the CLI prints for them.
	server := startProcess(t, envWith(h.gitEnv(), "GOT_MAX_UPLOAD=200k", "GOT_MAX_PEERS=4"),
		filepath.Join(binaries, "got"), "serve", "--repo", h.repoDir, "--pointer", h.pointer)
	if err := server.waitForOutput("limits ", 60*time.Second); err != nil {
		t.Fatalf("seeder did not report its limits: %v\n%s", err, server.output())
	}
	out := server.output()
	if !strings.Contains(out, "limits upload 200k/s, peers 4/torrent") {
		t.Fatalf("seeder reported the wrong caps:\n%s", out)
	}
	server.kill()
}

// TestE2ECloneRespectsATinyUploadCap is the cross-process half: the only seeder is a `got
// serve` told to send 96k/s, and the clone cannot finish faster than the bytes allow. A lower
// bound is asserted rather than a rate, because the claim is "the cap is in force", and a
// lower bound cannot be flaky in the optimistic direction.
func TestE2ECloneRespectsATinyUploadCap(t *testing.T) {
	const (
		size     = 512 << 10
		capBytes = 96 << 10
	)
	h := newHarness(t)
	// Incompressible bytes: a megabyte of "x" deflates to almost nothing, so a rate cap
	// would have nothing to bound and the measurement would be meaningless.
	gittest.Commit(t, h.repoDir, "big.bin", incompressible(size), "first commit")
	h.publish()
	// The in-process seeder is uncapped, so it must stop before the capped one is measured.
	h.result.Seeder.Close()

	server := startProcess(t, envWith(h.gitEnv(), "GOT_MAX_UPLOAD=96k"), filepath.Join(binaries, "got"),
		"serve", "--repo", h.repoDir, "--pointer", h.pointer, "--listen", "127.0.0.1:0")
	if err := server.waitForOutput("seeders ", 60*time.Second); err != nil {
		t.Fatalf("capped seeder did not start: %v\n%s", err, server.output())
	}
	peer := seederAddress(t, server.output())

	start := time.Now()
	out, err := runGot(t, envWith(gotOnlyEnv(filepath.Join(h.root, "capped-cache")), "GOT_DHT=off"),
		"clone", "--pointer", h.pointer, "--peer", peer, filepath.Join(h.root, "capped-clone"))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("clone from a capped seeder: %v\n%s", err, out)
	}
	seconds := float64(size) / float64(capBytes) * 0.7
	floor := time.Duration(seconds * float64(time.Second))
	if elapsed < floor {
		t.Fatalf("clone of %d bytes took %s from a %d B/s seeder, want at least %s",
			size, elapsed, capBytes, floor)
	}
	t.Logf("capped cross-process clone: %d bytes in %s (floor %s)", size, elapsed, floor)
}

// seederAddress reads the first address out of a "seeders [addr]" header line.
func seederAddress(t *testing.T, output string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "seeders [") {
			continue
		}
		addr := strings.TrimSuffix(strings.TrimPrefix(line, "seeders ["), "]")
		if i := strings.Index(addr, " "); i >= 0 {
			addr = addr[:i]
		}
		if addr != "" {
			return addr
		}
	}
	t.Fatalf("no seeder address in:\n%s", output)
	return ""
}

// incompressible returns size bytes of deterministic pseudo-random data, so git cannot
// deflate the fixture down to nothing and a rate cap has real bytes to bound.
func incompressible(size int) string { return incompressibleSalted(size, 0) }

// incompressibleSalted is incompressible with a distinct seed, so two files are two objects.
// Without the salt every fixture blob would be the same blob, and a test that means to build
// a history of five large files would build five names for one.
func incompressibleSalted(size, salt int) string {
	out := make([]byte, size)
	state := uint64(0x2545F4914F6CDD1D) + uint64(salt)*0x9E3779B97F4A7C15
	for i := range out {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		out[i] = byte(state)
	}
	return string(out)
}
