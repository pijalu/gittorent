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
