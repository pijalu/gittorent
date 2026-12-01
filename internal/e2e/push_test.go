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
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestE2EPushThroughHelper is the M26 acceptance: a real `git push` rides the
// remote helper into the daemon's authenticated receive-pack, the push
// becomes the next published sequence with a live seed, and a fresh clone
// through the pointer serves the pushed commit (§12.2, §12.4).
func TestE2EPushThroughHelper(t *testing.T) {
	if testing.Short() {
		t.Skip("push E2E starts real subprocesses")
	}
	h := newHarness(t)
	h.publish()

	// The publishing daemon: owns the signing key, holds the repository
	// registered as a writable publisher source.
	d := startSeedingDaemon(t, h)
	daemonPort := waitForLiveSeed(t, d)

	pointer := h.pointer

	// A developer clone commits ahead and pushes through the got:: remote.
	clientDir := filepath.Join(h.root, "push-client")
	gittest.Clone(t, h.repoDir, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed through the helper\n", "pushed commit")
	pushEnv := envWith(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+d.stateDir,
		"GOT_DHT=off",
	)
	pushEnv = prependPath(pushEnv, binaries)
	h.mustGitEnv(t, pushEnv, clientDir, "remote", "set-url", "origin", "got::"+pointer)
	pushCmd := gittest.Command(nil, clientDir, "push", "origin", "main")
	pushCmd.Env = pushEnv
	pushRaw, pushErr := pushCmd.CombinedOutput()
	pushOut := string(pushRaw)
	if pushErr != nil {
		t.Fatalf("git push through the helper: %v\n%s", pushErr, pushOut)
	}
	t.Logf("git push output:\n%s", pushOut)

	// The daemon published the push as the next sequence and serves it.
	if err := h.waitForSequence(2, 30*time.Second); err != nil {
		out, statusErr := d.runGot("daemon", "status", "--json")
		t.Fatalf("pointer did not reach sequence 2 after the push: %v (status %s, %v)", err, out, statusErr)
	}

	// A fresh consumer clone through the pointer must see the pushed commit.
	cloneDir := filepath.Join(h.root, "push-clone")
	cache := filepath.Join(h.root, "push-cache")
	clone := startProcess(t,
		envWith(gotOnlyEnv(cache), "GOT_NO_DAEMON=1", "GOT_DHT=off"),
		filepath.Join(binaries, "got"), "clone", "--pointer", pointer,
		"--peer", "127.0.0.1:"+daemonPort, "--offline", cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("fresh clone after push: %v", err)
	}
	head := strings.TrimSpace(gittest.Git(t, cloneDir, "rev-parse", "HEAD"))
	want := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main"))
	if head != want {
		t.Fatalf("fresh clone head = %s, want the pushed %s", head, want)
	}
	b, err := os.ReadFile(filepath.Join(cloneDir, "pushed.txt"))
	if err != nil || string(b) != "pushed through the helper\n" {
		t.Fatalf("fresh clone pushed.txt = %q, %v", b, err)
	}

	// The `got push` wrapper drives the same helper: a second commit rides it
	// to the next sequence without typing any got-specific arguments.
	gittest.Commit(t, clientDir, "pushed2.txt", "pushed with got push\n", "second pushed commit")
	gotPush := exec.Command(filepath.Join(binaries, "got"), "push", "origin", "main")
	gotPush.Dir = clientDir
	gotPush.Env = pushEnv
	gotRaw, gotErr := gotPush.CombinedOutput()
	if gotErr != nil {
		t.Fatalf("got push through the wrapper: %v\n%s", gotErr, gotRaw)
	}
	t.Logf("got push output:\n%s", gotRaw)
	if err := h.waitForSequence(3, 30*time.Second); err != nil {
		t.Fatalf("pointer did not reach sequence 3 after got push: %v", err)
	}
	clone2Dir := filepath.Join(h.root, "push-clone-2")
	clone2 := startProcess(t,
		envWith(gotOnlyEnv(filepath.Join(h.root, "push-cache-2")), "GOT_NO_DAEMON=1", "GOT_DHT=off"),
		filepath.Join(binaries, "got"), "clone", "--pointer", pointer,
		"--peer", "127.0.0.1:"+daemonPort, "--offline", clone2Dir)
	if err := clone2.wait(); err != nil {
		t.Fatalf("second fresh clone: %v", err)
	}
	head2 := strings.TrimSpace(gittest.Git(t, clone2Dir, "rev-parse", "HEAD"))
	want2 := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main"))
	if head2 != want2 {
		t.Fatalf("second fresh clone head = %s, want the got-pushed %s", head2, want2)
	}
}

// prependPath puts dir first on the PATH entries of env, so `git push`
// resolves the freshly built git-remote-got.
func prependPath(env []string, dir string) []string {
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + dir + string(os.PathListSeparator) + kv[len("PATH="):]
			return env
		}
	}
	return append(env, "PATH="+dir)
}
