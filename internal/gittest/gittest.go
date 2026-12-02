// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gittest provides helpers that drive real canonical Git in tests.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Git runs git with args in dir and fails the test on error.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := GitOutput(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// GitOutput runs git with args in dir, returning combined output.
func GitOutput(dir string, args ...string) (string, error) {
	out, err := Command(nil, dir, args...).CombinedOutput()
	return string(out), err
}

// Command returns a git command set up with the deterministic environment every
// helper here uses. It exists for callers that need stdin or a separate stdout;
// t may be nil when no test helper is needed.
func Command(t *testing.T, dir string, args ...string) *exec.Cmd {
	if t != nil {
		t.Helper()
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Global and system config are excluded so a runner cannot leak settings
	// into the test (Git for Windows ships core.autocrlf=true, which rewrites
	// every checked-out file and breaks byte comparisons).
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
		"GIT_AUTHOR_NAME=got test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=got test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_AUTHOR_DATE=2026-11-27T00:00:00Z",
		"GIT_COMMITTER_DATE=2026-11-27T00:00:00Z",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
	)
	return cmd
}

// InitWorktree creates a repository with an initial commit on the given branch.
func InitWorktree(t *testing.T, dir, branch string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	Git(t, dir, "init", "-q", "-b", branch)
	Git(t, dir, "config", "user.name", "got test")
	Git(t, dir, "config", "user.email", "test@example.com")
	return Commit(t, dir, "README.md", "# test\n", "initial commit")
}

// Commit writes file with content and commits it, returning the new commit ID.
func Commit(t *testing.T, dir, file, content, message string) string {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	Git(t, dir, "add", "--", file)
	Git(t, dir, "commit", "-q", "-m", message)
	return strings.TrimSpace(Git(t, dir, "rev-parse", "HEAD"))
}

// Head returns the commit ID of HEAD in dir.
func Head(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(Git(t, dir, "rev-parse", "HEAD"))
}

// Clone makes a local clone of src into dir.
func Clone(t *testing.T, src, dir string) {
	t.Helper()
	if out, err := GitOutput("", "clone", "-q", src, dir); err != nil {
		t.Fatalf("clone %s: %v\n%s", src, err, out)
	}
}
