// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCLIInitRegistersTheClientPath pins where a relative repository path is
// resolved: on the client that ran the command, never against the daemon's
// working directory. The daemon here is started from the state root while the
// client runs in a nested directory, so a relative --repo can only land
// correctly if the registration hook absolutizes it before handing it to the
// daemon.
func TestCLIInitRegistersTheClientPath(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)

	// The daemon starts first, its working directory the state root; the
	// client then works in a different directory below the same root.
	stopDaemon(t, bin, root)
	if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}

	// The client's repository is `project` relative to the client's own
	// directory — the spelling `got init --repo project` produces.
	client := filepath.Join(root, "client")
	if err := os.MkdirAll(client, 0o700); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(client, "project")
	out, err := runGotIn(t, bin, client, root, "init", "--repo", "project", "--bare")
	if err != nil {
		t.Fatalf("got init: %v\n%s", err, out)
	}
	if strings.Contains(out, "daemon registration after init") {
		t.Fatalf("init warned about registration instead of resolving the client path:\n%s", out)
	}

	// The record names the repository as the client saw it: the absolute,
	// canonical client path — not the daemon's working directory, not a
	// relative spelling the next command cannot reuse.
	want, err := evalSymlinksMaybe(repoDir)
	if err != nil {
		t.Fatalf("canonicalize %s: %v", repoDir, err)
	}
	out, err = runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list: %v\n%s", err, out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("repo list %q, want the client-resolved path %s", out, want)
	}
}

// TestCLIInitRegistersTheWorktreeGitDir pins the publisher source for an
// ordinary working copy: got records live in the git directory, so the
// registration the default `got init` performs must land as the repository's
// git dir — otherwise the default flow never registers at all and every
// command warns about it.
func TestCLIInitRegistersTheWorktreeGitDir(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)

	stopDaemon(t, bin, root)
	if out, err := runGot(t, bin, root, "daemon", "start"); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}

	client := filepath.Join(root, "client")
	if err := os.MkdirAll(client, 0o700); err != nil {
		t.Fatal(err)
	}
	// No --bare: the default worktree layout, whose got records live under
	// <repo>/.git/got.
	out, err := runGotIn(t, bin, client, root, "init", "--repo", "project")
	if err != nil {
		t.Fatalf("got init: %v\n%s", err, out)
	}
	if strings.Contains(out, "daemon registration after init") {
		t.Fatalf("init warned about registration instead of registering the git dir:\n%s", out)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(client, "project", ".git"))
	if err != nil {
		t.Fatalf("canonicalize git dir: %v", err)
	}
	out, err = runGot(t, bin, root, "daemon", "repo", "list")
	if err != nil {
		t.Fatalf("repo list: %v\n%s", err, out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("repo list %q, want the git dir %s registered as a publisher source", out, want)
	}
}

// runGotIn is runGotEnv with the command's working directory pinned, so a
// test can put the client and the daemon in different directories.
func runGotIn(t *testing.T, bin, dir, stateDir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOT_DAEMON_STATE_DIR="+stateDir, "GOT_DHT=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// evalSymlinksMaybe canonicalizes a path the way the registry does, falling
// back to the raw spelling when the platform cannot.
func evalSymlinksMaybe(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
