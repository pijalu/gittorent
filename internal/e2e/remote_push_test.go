// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestE2ERemoteDaemonPushNeedsAdmin is the M26 remote half (§12.1, §12.4): an
// administrator pushes through the authenticated TLS channel — the daemon
// commits, publishes the next sequence, and serves it — while the ordinary
// client account is refused before any pack byte is read.
func TestE2ERemoteDaemonPushNeedsAdmin(t *testing.T) {
	if testing.Short() {
		t.Skip("remote push E2E starts real subprocesses")
	}
	h := newHarness(t)
	h.publish()
	gitDir := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "--absolute-git-dir"))

	// The operator's remote daemon with the publisher source inside its
	// configured source roots, so `repo add` over TLS may register it.
	dir := filepath.Join(h.root, "remote-push-daemon")
	state := filepath.Join(dir, "state")
	cache := filepath.Join(dir, "cache")
	cert, key := writeLoopbackCertificate(t, filepath.Join(dir, "remote-tls"))
	basicPath := filepath.Join(dir, "basic.json")
	d := startDaemonArgs(t, filepath.Join(binaries, "got"), state, "GOT_CACHE="+cache,
		"daemon", "start",
		"--remote-listen", "127.0.0.1:0",
		"--remote-tls-cert", cert,
		"--remote-tls-key", key,
		"--remote-basic-file", writeRemoteCredentials(t, basicPath),
		"--remote-source-roots", h.root,
	)
	listen := waitForRemoteListen(t, d)

	adminEnv := prependPath(envWith(os.Environ(),
		"GOT_DAEMON_ENDPOINT="+listen,
		"GOT_REMOTE_CA="+cert,
		"GOT_REMOTE_USER="+remoteAdminUser,
		"GOT_DAEMON_PASSWORD="+remoteAdminPassword,
		"GOT_DHT=off",
	), binaries)

	// The operator registers the publisher source over TLS: the daemon owns
	// the writable copy from here on. The registered path is the git dir,
	// where the publisher record and signing key live.
	if out, err := runGot(t, adminEnv, "daemon", "repo", "add", gitDir); err != nil {
		t.Fatalf("remote repo add: %v\n%s", err, out)
	}

	// A developer clone commits ahead and pushes as the administrator.
	clientDir := filepath.Join(h.root, "remote-push-client")
	gittest.Clone(t, h.repoDir, clientDir)
	gittest.Commit(t, clientDir, "remote-push.txt", "pushed to the remote daemon\n", "remote push commit")
	mustSetRemoteOrigin(t, h, clientDir, adminEnv)
	pushCmd := gittest.Command(nil, clientDir, "push", "origin", "main")
	pushCmd.Env = adminEnv
	if raw, err := pushCmd.CombinedOutput(); err != nil {
		t.Fatalf("admin push to the remote daemon: %v\n%s", err, raw)
	}
	if err := h.waitForSequence(2, 30*time.Second); err != nil {
		t.Fatalf("pointer did not reach sequence 2 after the remote push: %v", err)
	}

	// The remote daemon's persistent seed serves the pushed sequence.
	port := waitForLiveSeed(t, d)
	cloneDir := cloneFromDaemon(t, h, d, port)
	head := strings.TrimSpace(gittest.Git(t, cloneDir, "rev-parse", "HEAD"))
	want := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main"))
	if head != want {
		t.Fatalf("fresh clone after the remote push: head %s, want the pushed %s", head, want)
	}
	verifyClone(t, h, cloneDir, port, want, "remote-push.txt")

	// The ordinary client account is refused before any pack byte: the
	// refusal names the administrator requirement and moves nothing.
	gittest.Commit(t, clientDir, "remote-push2.txt", "client attempt\n", "client push commit")
	clientEnv := prependPath(envWith(os.Environ(),
		"GOT_DAEMON_ENDPOINT="+listen,
		"GOT_REMOTE_CA="+cert,
		"GOT_REMOTE_USER="+remoteClientUser,
		"GOT_DAEMON_PASSWORD="+remoteClientPassword,
		"GOT_DHT=off",
	), binaries)
	pushCmd2 := gittest.Command(nil, clientDir, "push", "origin", "main")
	pushCmd2.Env = clientEnv
	raw2, err := pushCmd2.CombinedOutput()
	if err == nil {
		t.Fatalf("non-admin push was accepted:\n%s", raw2)
	}
	if !strings.Contains(string(raw2), "administrator") {
		t.Fatalf("non-admin push refusal does not name the requirement:\n%s", raw2)
	}
	data, rerr := os.ReadFile(h.pointer)
	if rerr != nil || !strings.Contains(string(data), `"sequence":2`) {
		t.Fatalf("pointer after the refused push moved: %s (%v)", string(data), rerr)
	}
}

// mustSetRemoteOrigin points the clone's origin at the repository's own
// pointer file, the only push target the helper accepts.
func mustSetRemoteOrigin(t *testing.T, h *harness, clientDir string, env []string) {
	t.Helper()
	h.mustGitEnv(t, env, clientDir, "remote", "set-url", "origin", "got::"+h.pointer)
}
