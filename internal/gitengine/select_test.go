// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitengine_test

import (
	"context"
	"os/exec"
	"testing"

	"github.com/pijalu/gittorent/internal/gitengine"
)

// TestOpenPrefersCanonicalGit pins the priority half of the rule: when a usable
// `git` is on PATH it stays the engine, because its bytes are the reference
// implementation's.
func TestOpenPrefersCanonicalGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no canonical git on PATH to prefer")
	}
	engine, err := gitengine.Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !engine.Canonical() || engine.Name != "git" {
		t.Fatalf("engine = %q, want the canonical runner", engine.Name)
	}
	if engine.FallbackReason != nil {
		t.Fatalf("canonical engine carries a fallback reason: %v", engine.FallbackReason)
	}
}

// TestOpenFallsBackWithoutGitOnPath is the other half: with PATH scrubbed, the
// pipeline still gets an engine, and it is the built-in one.
func TestOpenFallsBackWithoutGitOnPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if found, err := exec.LookPath("git"); err == nil {
		t.Fatalf("git is still reachable at %s; the test would prove nothing", found)
	}
	engine, err := gitengine.Open(context.Background())
	if err != nil {
		t.Fatalf("Open without git: %v", err)
	}
	if engine.Canonical() || engine.Name != "go-git" {
		t.Fatalf("engine = %q, want the built-in go-git backend", engine.Name)
	}
	if engine.FallbackReason == nil {
		t.Fatal("the fallback engine does not record why canonical git was skipped")
	}
}
