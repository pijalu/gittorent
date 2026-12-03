// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
)

// daemonStatus mirrors the `got daemon status --json` document this test reads.
type daemonStatus struct {
	Running    bool     `json:"running"`
	PID        int      `json:"pid"`
	Listen     string   `json:"listen"`
	SwarmAddrs []string `json:"swarmAddrs"`
}

// daemonProc is the real detached daemon behind one state dir.
type daemonProc struct {
	t        *testing.T
	bin      string
	stateDir string
	env      []string
}

// startDaemon starts (or reuses) the local daemon for stateDir and waits until
// status reports it running with a swarm address.
func startDaemon(t *testing.T, bin, stateDir string, extra ...string) *daemonProc {
	t.Helper()
	env := envWith(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+stateDir,
		"GOT_DHT=off",
	)
	env = envWith(env, extra...)
	d := &daemonProc{t: t, bin: bin, stateDir: stateDir, env: env}
	cmd := exec.Command(bin, "daemon", "start")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("daemon start: %v\n%s", err, out)
	}
	t.Cleanup(d.stop)
	d.waitReady()
	return d
}

// waitReady polls `daemon status --json` until the daemon reports running with
// at least one swarm address.
func (d *daemonProc) waitReady() {
	d.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		st, err := d.status()
		if err == nil && st.Running && len(st.SwarmAddrs) > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	d.t.Fatalf("daemon at %s never became ready with swarm addresses", d.stateDir)
}

// status runs `got daemon status --json`.
func (d *daemonProc) status() (daemonStatus, error) {
	var st daemonStatus
	cmd := exec.Command(d.bin, "daemon", "status", "--json")
	cmd.Env = d.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return st, err
	}
	return st, nil
}

// daemonStatistics runs `got daemon statistics --json` and decodes it.
type daemonStatisticsDoc struct {
	VerifiedBytesDownloaded int64 `json:"VerifiedBytesDownloaded"`
	VerifiedBytesUploaded   int64 `json:"VerifiedBytesUploaded"`
	Torrents                int32 `json:"Torrents"`
	ActivePeers             int32 `json:"ActivePeers"`
}

func daemonStatistics(t *testing.T, d *daemonProc) (daemonStatisticsDoc, error) {
	var doc daemonStatisticsDoc
	t.Helper()
	cmd := exec.Command(d.bin, "daemon", "statistics", "--json")
	cmd.Env = d.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return doc, err
	}
	err = json.Unmarshal(out, &doc)
	return doc, err
}

// stop drains the daemon and waits for the exit; a stopped daemon must be gone.
func (d *daemonProc) stop() {
	if d.t == nil {
		return
	}
	cmd := exec.Command(d.bin, "daemon", "stop")
	cmd.Env = d.env
	_, _ = cmd.CombinedOutput()
}

// runGot runs one got command against this daemon's state dir.
func (d *daemonProc) runGot(args ...string) (string, error) {
	d.t.Helper()
	cmd := exec.Command(d.bin, args...)
	cmd.Env = d.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestE2EDaemonKeepsSeedingAfterCommandExits is the M23.3 acceptance: the
// command that published exits, and a brand-new client still downloads and
// verifies the signed refs from the daemon's persistent seed — the swarm never
// depends on the CLI process that happened to start it.
func TestE2EDaemonKeepsSeedingAfterCommandExits(t *testing.T) {
	if testing.Short() {
		t.Skip("daemon E2E starts real subprocesses")
	}
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "extra.txt", "daemon seed payload\n", "second commit")
	first := h.publish()

	d := startSeedingDaemon(t, h)
	daemonPort := waitForLiveSeed(t, d)

	// The command that published exits: its seeder closes, the swarm must
	// keep living in the daemon.
	first.Seeder.Close()
	cloneDir := cloneFromDaemon(t, h, d, daemonPort)
	verifyClone(t, h, cloneDir, daemonPort, first.Snapshot.Head.OID)
}

// startSeedingDaemon brings up the daemon that owns its own cache root and
// registers the publisher git dir, so recovery seeds the staged bytes in place.
func startSeedingDaemon(t *testing.T, h *harness) *daemonProc {
	t.Helper()
	daemonRoot := filepath.Join(h.root, "daemon")
	d := startDaemon(t, filepath.Join(binaries, "got"), filepath.Join(daemonRoot, "state"),
		"GOT_CACHE="+filepath.Join(daemonRoot, "cache"))
	gitDir := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "--absolute-git-dir"))
	out, err := d.runGot("daemon", "repo", "add", gitDir)
	if err != nil || !strings.Contains(out, "got2") {
		t.Fatalf("daemon repo add %s: %v\n%s", gitDir, err, out)
	}
	return d
}

// waitForLiveSeed waits until the daemon's engine reports the registered
// torrents — a seed that never became ready cannot hide behind a later clone
// timeout — then reports the swarm port the fresh clone should dial.
func waitForLiveSeed(t *testing.T, d *daemonProc) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if stats, serr := daemonStatistics(t, d); serr == nil && stats.Torrents > 0 {
			t.Logf("daemon statistics after repo add: %+v", stats)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon never reported torrents after repo add")
		}
		time.Sleep(200 * time.Millisecond)
	}
	st, err := d.status()
	if err != nil {
		t.Fatalf("daemon status: %v", err)
	}
	if len(st.SwarmAddrs) == 0 {
		t.Fatalf("daemon reports no swarm addresses: %+v", st)
	}
	port := swarmPort(t, st.SwarmAddrs)
	t.Logf("daemon swarm addrs %v", st.SwarmAddrs)
	// The probe must not linger: a half-open socket to the swarm port makes the
	// daemon burn its handshake timeout on a connection that never speaks.
	probe, perr := net.DialTimeout("tcp", "127.0.0.1:"+port, 2*time.Second)
	if perr != nil {
		t.Errorf("daemon swarm port %s is not accepting TCP: %v", port, perr)
	} else {
		_ = probe.Close()
		t.Logf("daemon swarm port %s accepts TCP", port)
	}
	return port
}

// cloneFromDaemon runs the fresh client: its own cache, hinted only at the
// daemon's swarm port. GOT_NO_DAEMON=1 keeps the consumer off any local daemon:
// this clone must ride the publisher daemon's swarm (M23.3), not quietly start
// a seeder of its own. --offline pins the same hints-only contract the swarm
// test uses, so the run never waits on a DHT that loopback cannot answer.
func cloneFromDaemon(t *testing.T, h *harness, d *daemonProc, daemonPort string) string {
	t.Helper()
	cloneDir := filepath.Join(h.root, "fresh-clone")
	cache := filepath.Join(h.root, "fresh-cache")
	clone := startProcess(t,
		envWith(gotOnlyEnv(cache), "GOT_NO_DAEMON=1", "GOT_DHT=off"),
		filepath.Join(binaries, "got"), "clone", "--pointer", h.pointer,
		"--peer", "127.0.0.1:"+daemonPort, "--offline", cloneDir)
	// Watch the daemon's view of the swarm while the clone runs: if the clone
	// starves, the daemon's own counters say whether it ever saw the consumer.
	watchStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watchStop:
				return
			case <-ticker.C:
				if stats, serr := daemonStatistics(t, d); serr == nil {
					t.Logf("daemon during clone: %+v", stats)
				}
			}
		}
	}()
	cloneErr := clone.wait()
	close(watchStop)
	if cloneErr != nil {
		if logData, rerr := os.ReadFile(filepath.Join(d.stateDir, "daemon-startup.log")); rerr == nil {
			t.Logf("daemon startup log:\n%s", logData)
		}
		if regData, rerr := os.ReadFile(filepath.Join(d.stateDir, "registry.json")); rerr == nil {
			t.Logf("daemon registry:\n%s", regData)
		}
		t.Fatalf("fresh clone from persistent daemon seed: %v\n%s", cloneErr, clone.output())
	}
	return cloneDir
}

// verifyClone proves the clone is the signed publication, not merely bytes:
// every ref is present through the helper, HEAD matches the signed snapshot,
// the mirror passes git's own integrity check, and the working tree is whole.
// wantFile, when not empty, must exist in the clone's working tree.
func verifyClone(t *testing.T, h *harness, cloneDir, daemonPort, wantHead string, wantFile ...string) {
	t.Helper()
	// ls-remote goes through the remote helper against the recorded follow:
	// origin: the pinned publication must answer the lookup, and its bytes come
	// from the daemon's persistent seed — the helper is hinted at the daemon's
	// swarm address for the same reason the clone was, and bounded so an
	// unreachable origin fails fast instead of hanging the run.
	lsRemote := h.mustGitEnv(t,
		envWith(h.gitEnv(), "GOT_PEERS=127.0.0.1:"+daemonPort, "GOT_FETCH_TIMEOUT=30s"),
		cloneDir, "ls-remote", "origin")
	if !strings.Contains(lsRemote, "refs/heads/main") {
		t.Fatalf("fresh clone ls-remote:\n%s", lsRemote)
	}
	if head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD")); head != wantHead {
		t.Fatalf("fresh clone HEAD = %s, want %s", head, wantHead)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")
	if len(wantFile) > 0 {
		if _, err := os.Stat(filepath.Join(cloneDir, wantFile[0])); err != nil {
			t.Fatalf("fresh clone is missing %s: %v", wantFile[0], err)
		}
	}
}

// swarmPort picks the single port every swarm address must share; a daemon
// whose sockets disagree on the port would hand out hints that dial at random.
func swarmPort(t *testing.T, addrs []string) string {
	t.Helper()
	port := ""
	for _, addr := range addrs {
		_, p, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatalf("swarm address %q is not host:port", addr)
		}
		if port == "" {
			port = p
		} else if port != p {
			t.Fatalf("swarm addresses disagree on port: %v", addrs)
		}
	}
	if port == "" {
		t.Fatal("no swarm address to dial")
	}
	return port
}
