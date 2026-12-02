// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestBaseCommandsWithoutGitOnPath walks the local vocabulary with PATH
// scrubbed: the same commands the canonical-git test drives, this time on a
// machine that has no `git` at all. It is the CLI half of M18 — the pipeline
// tests prove publish and clone survive, this one proves the user-facing
// commands never needed git in the first place.
func TestBaseCommandsWithoutGitOnPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	// init registers with the local daemon under the default policy; the test
	// must stay direct so it never starts or contacts the developer's daemon.
	t.Setenv("GOT_NO_DAEMON", "1")
	if found, err := exec.LookPath("git"); err == nil {
		t.Fatalf("git is still reachable at %s; the test would prove nothing", found)
	}

	dir := t.TempDir()
	t.Chdir(dir)

	requireRun(t, "init", "--branch", "main", "--user", "got test <test@example.com>")
	writeFile(t, dir, "README.md", "# no git\n")
	requireRun(t, "add", "README.md")
	requireRun(t, "commit", "-m", "initial commit")
	requireRun(t, "status")
	requireRun(t, "log", "--oneline")

	writeFile(t, dir, "README.md", "# no git\nmore\n")
	requireRun(t, "add")
	requireRun(t, "commit", "-m", "second commit")
	if patch := captureRun(t, "diff", "HEAD~1", "HEAD"); !strings.Contains(patch, "+more") {
		t.Fatalf("got diff = %q, want the added line", patch)
	}

	requireRun(t, "branch", "topic")
	requireRun(t, "checkout", "topic")
	requireRun(t, "checkout", "main")
	requireRun(t, "tag", "-m", "release one", "v1")
	if out := captureRun(t, "log", "--oneline"); strings.Count(out, "\n") < 2 {
		t.Fatalf("got log without git = %q, want both commits", out)
	}
	// version and help must not shell out either.
	requireRun(t, "version")
	requireRun(t, "help")
}
