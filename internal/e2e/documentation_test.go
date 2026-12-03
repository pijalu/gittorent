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
)

// TestE2EDocumentationQuickstarts executes the same publisher and consumer
// procedures whose real console output is quoted in the beginner documentation.
func TestE2EDocumentationQuickstarts(t *testing.T) {
	if testing.Short() {
		t.Skip("documentation quickstarts start real subprocesses")
	}
	root := t.TempDir()
	command := exec.Command("sh", filepath.Join(moduleRoot, "scripts", "documentation-quickstart.sh"), root, binaries)
	command.Env = envWith(os.Environ(), "LC_ALL=C")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("documentation quickstarts: %v\n%s", err, output)
	}
	text := string(output)
	for _, want := range []string{
		"share gotp1:", "sequence 1", "sequence 2", "sequence 3",
		"fast-forward", "rebased 1 commit(s)", "verified downloaded",
		"got daemon jobs list", "got cache info", "got seed", "got serve", "got push origin main",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("quickstart transcript does not contain %q", want)
		}
	}
	consumer := filepath.Join(root, "consumer")
	for _, name := range []string{"README.md", "pushed.txt", "pushed-again.txt", "local-note.txt"} {
		if _, err := os.Stat(filepath.Join(consumer, name)); err != nil {
			t.Errorf("consumer is missing %s after pull/rebase: %v", name, err)
		}
	}
	h := &harness{t: t}
	h.mustGit(consumer, "fsck", "--strict", "--no-dangling", "--no-progress")
	log := h.mustGit(consumer, "log", "--format=%s", "-3")
	if !strings.Contains(log, "consumer note") || !strings.Contains(log, "second pushed commit") {
		t.Fatalf("consumer history is not the rebased publisher history:\n%s", log)
	}
}
