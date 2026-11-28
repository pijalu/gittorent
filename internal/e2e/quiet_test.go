// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// libraryNoise matches the lines the torrent library writes about its own internals: a
// level tag in square brackets (or the anacrolix WRN/INF/DBG word) followed by a message.
// got's own output never looks like this.
func libraryNoise(output string) []string {
	var found []string
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.Contains(trimmed, "msg=\""),
			strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, " WRN "),
			strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, " INF "),
			strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, " DBG "),
			strings.Contains(trimmed, "github.com/anacrolix/"):
			found = append(found, trimmed)
		}
	}
	return found
}

// TestE2ECloneIsQuietOnSuccess is the user-visible half of internal/logx: a clone that
// succeeds must not print the libraries' narration of piece bookkeeping and peer churn.
// Seven WRN lines on an exit-0 clone teach the reader to ignore stderr, which is where the
// real failures appear.
//
// The other half — GOT_DEBUG=1 restores that narration — is asserted in
// internal/logx.TestDebugSwitchRestoresLibraryLogging rather than here, because a small
// local transfer gives the library nothing to say even at debug level, so an e2e test of it
// could only be flaky or vacuous.
func TestE2ECloneIsQuietOnSuccess(t *testing.T) {
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "one.txt", "one\n", "first commit")
	h.publish()

	cloneDir := filepath.Join(h.root, "quiet-clone")
	out, err := runGot(t, gotOnlyEnv(h.cache), "clone", "--pointer", h.pointer, cloneDir)
	if err != nil {
		t.Fatalf("got clone: %v\n%s", err, out)
	}
	if noise := libraryNoise(out); len(noise) != 0 {
		t.Fatalf("a successful clone printed %d library line(s):\n%s", len(noise), strings.Join(noise, "\n"))
	}
	if !strings.Contains(out, "remote origin") {
		t.Fatalf("clone said nothing about the origin it recorded:\n%s", out)
	}
}
