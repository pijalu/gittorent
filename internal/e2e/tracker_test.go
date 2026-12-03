// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/testtracker"
)

// This file is the tracker gates of docs/plan/tracker.md, driven end to end
// through real announces against a real (loopback) tracker:
//
//	gate 2 — a publisher configured with --tracker announces started for
//	         every torrent of the publication;
//	gate 3 — a fresh consumer with DHT off and no peer hints clones through
//	         the tracker alone;
//	gate 4 — a stopping publisher announces stopped;
//	gate 5 — a magnet link's tr= hints announce and discover;
//	gate 6 — `got daemon start --tracker` announces, persists daemon.json and
//	         reports the set through status;
//	gate 7 — --no-announce silences announces but keeps the carriers, and
//	         --offline --tracker stays legal.

// publishTrackers publishes and seeds with one announce tier — the
// in-process form of `got publish --tracker URL`.
func (h *harness) publishTrackers(t *testing.T, trackerURL string) *publish.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    h.repoDir,
		PointerPath: h.pointer,
		TorrentPath: h.torrent,
		// Loopback, for the same reason the plain harness pins it: the suite
		// runs on one machine, and the announced endpoint must be the one the
		// recorder hands back.
		ListenAddr: "127.0.0.1:0",
		Trackers:   [][]string{{trackerURL}},
		Now:        func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish with tracker: %v", err)
	}
	h.result = result
	t.Cleanup(result.Seeder.Close)
	return result
}

// eventually polls until cond is true or the timeout passes, so announce
// timing never turns into a sleep-based race.
func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s within %s", what, timeout)
}

// TestE2ETrackerDiscovery is gates 2, 3 and 4 in one swarm: publish onto the
// recorder, strip the peers from the pointer so the tracker is the only
// discovery channel left, clone with DHT off from a fresh cache, then stop
// the publisher and watch it leave.
func TestE2ETrackerDiscovery(t *testing.T) {
	if testing.Short() {
		t.Skip("tracker E2E drives real announces")
	}
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatalf("testtracker: %v", err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "tracker.txt", "found through the tracker\n", "tracker commit")
	result := h.publishTrackers(t, tr.URL())

	// Gate 2: the publisher announced started for the snapshot torrent and
	// for every chunk torrent it mounted.
	eventually(t, 20*time.Second, "publisher started announces for every torrent", func() bool {
		if tr.Started(result.SnapshotArtifact.InfoHash) == 0 {
			return false
		}
		for _, chunk := range result.Chunks {
			if tr.Started(chunk.InfoHash) == 0 {
				return false
			}
		}
		return true
	})

	// Gate 3's locator: the same pointer with the peers removed, so the
	// tracker tier is the only discovery left. The pointer is an unsigned
	// locator document; the signed snapshot and the digests are untouched.
	trackerOnly := filepath.Join(h.root, "tracker-only-pointer.json")
	stripPeers(t, h.pointer, trackerOnly)

	cloneDir := filepath.Join(h.root, "tracker-only-clone")
	cache := filepath.Join(h.root, "tracker-only-cache")
	env := envWith(h.gitEnv(), "GOT_CACHE="+cache, "GOT_FETCH_TIMEOUT=60s", "GOT_NO_TRACKER=0")
	clone := startProcess(t, env, filepath.Join(binaries, "got"),
		"clone", "--pointer", trackerOnly, "--offline", cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("tracker-only clone (no peers, DHT off): %v\n%s", err, clone.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "tracker.txt")); err != nil {
		t.Fatalf("tracker-only clone did not check out tracker.txt: %v", err)
	}
	head := strings.TrimSpace(h.mustGit(cloneDir, "rev-parse", "HEAD"))
	if head != result.Snapshot.Head.OID {
		t.Fatalf("tracker-only clone HEAD = %s, want %s", head, result.Snapshot.Head.OID)
	}
	h.mustGit(cloneDir, "fsck", "--strict", "--no-dangling", "--no-progress")

	// Two distinct processes announced the torrent the consumer actually
	// transferred: publisher and consumer on the chunk swarm. The snapshot
	// itself rides beside the pointer file, so a pointer clone reads it
	// locally and never mounts it — the chunk is the torrent the tracker had
	// to introduce, and the clone succeeding is the proof it worked.
	for _, chunk := range result.Chunks {
		if got := len(tr.Peers(chunk.InfoHash)); got < 2 {
			t.Fatalf("tracker saw %d distinct peers for chunk %s, want publisher and consumer",
				got, chunk.InfoHash)
		}
	}

	// Gate 4: the publisher leaving the swarm is recorded.
	result.Seeder.Close()
	eventually(t, 20*time.Second, "publisher stopped announce", func() bool {
		return tr.Stopped(result.SnapshotArtifact.InfoHash) >= 1
	})
}

// TestE2ETrackerMagnet is gate 5: the tr= hints a magnet carries announce to
// the tracker and are enough to find the swarm, with no pointer at all.
func TestE2ETrackerMagnet(t *testing.T) {
	if testing.Short() {
		t.Skip("tracker E2E drives real announces")
	}
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatalf("testtracker: %v", err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "magnet.txt", "found through tr=\n", "magnet commit")
	result := h.publishTrackers(t, tr.URL())

	if !strings.Contains(result.Magnet, "tr=") {
		t.Fatalf("magnet %q carries no tr= hints", result.Magnet)
	}
	// The link is the only input; DHT is off, so the publisher's x.pe hint is
	// what makes it resolvable, and the tr= hints are what the consumer
	// announces to once the torrent mounts (the tracker sees both peers).
	cloneDir := filepath.Join(h.root, "magnet-tracker-clone")
	cache := filepath.Join(h.root, "magnet-tracker-cache")
	env := envWith(gotOnlyEnv(cache), "GOT_FETCH_TIMEOUT=60s", "GOT_NO_TRACKER=0")
	clone := startProcess(t, env, filepath.Join(binaries, "got"), "clone", "--magnet", result.Magnet, cloneDir)
	if err := clone.wait(); err != nil {
		t.Fatalf("magnet clone through tr=: %v\n%s", err, clone.output())
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "magnet.txt")); err != nil {
		t.Fatalf("magnet clone did not check out magnet.txt: %v", err)
	}
	eventually(t, 10*time.Second, "two peers announced through the magnet's tr=", func() bool {
		return len(tr.Peers(result.SnapshotArtifact.InfoHash)) >= 2
	})
}

// TestE2EDaemonTracker is gate 6: the daemon takes --tracker, announces from
// its own process, persists the set in daemon.json (plain, editable JSON),
// and reports it through status; stopping the daemon announces stopped.
func TestE2EDaemonTracker(t *testing.T) {
	if testing.Short() {
		t.Skip("tracker E2E drives real announces")
	}
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatalf("testtracker: %v", err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "daemon.txt", "seeded by the daemon\n", "daemon commit")
	result := h.publishTrackers(t, tr.URL())
	result.Seeder.Close() // the daemon must stand on its own announce

	daemonRoot := filepath.Join(h.root, "daemon")
	stateDir := filepath.Join(daemonRoot, "state")
	env := envWith(os.Environ(),
		"GOT_DAEMON_STATE_DIR="+stateDir,
		"GOT_CACHE="+filepath.Join(daemonRoot, "cache"),
		"GOT_DHT=off",
	)
	start := exec.Command(filepath.Join(binaries, "got"), "daemon", "start", "--tracker", tr.URL())
	start.Env = env
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("daemon start --tracker: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		stop := exec.Command(filepath.Join(binaries, "got"), "daemon", "stop")
		stop.Env = env
		_, _ = stop.CombinedOutput()
	})

	// daemon.json is plain JSON on disk: read it without any got code, the
	// way an operator would.
	var doc struct {
		Trackers [][]string `json:"trackers"`
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "daemon.json"))
	if err != nil {
		t.Fatalf("read daemon.json: %v", err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("daemon.json is not plain JSON: %v", err)
	}
	if len(doc.Trackers) != 1 || doc.Trackers[0][0] != tr.URL() {
		t.Fatalf("daemon.json trackers = %v, want [[%s]]", doc.Trackers, tr.URL())
	}

	// Status reports the configured set, in JSON and for humans.
	assertDaemonStatusReportsTrackers(t, env, tr.URL())

	// Hand the daemon the published repository and let it seed: its own
	// process announces started, distinct from the (now closed) publisher.
	gitDir := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "--absolute-git-dir"))
	addOut, err := runDaemonGot(env, filepath.Join(binaries, "got"), "daemon", "repo", "add", gitDir)
	if err != nil || !strings.Contains(addOut, "got2") {
		t.Fatalf("daemon repo add: %v\n%s", err, addOut)
	}
	eventually(t, 30*time.Second, "daemon started announces", func() bool {
		return tr.Started(result.SnapshotArtifact.InfoHash) >= 2 // publisher + daemon
	})

	// Gate 4 at daemon scope: a graceful stop leaves the swarm.
	stop := exec.Command(filepath.Join(binaries, "got"), "daemon", "stop")
	stop.Env = env
	if out, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("daemon stop: %v\n%s", err, out)
	}
	eventually(t, 20*time.Second, "daemon stopped announce", func() bool {
		return tr.Stopped(result.SnapshotArtifact.InfoHash) >= 1
	})
}

// assertDaemonStatusReportsTrackers checks both status forms name the
// tracker set: the machine document and the human line.
func assertDaemonStatusReportsTrackers(t *testing.T, env []string, trackerURL string) {
	t.Helper()
	statusOut, err := runDaemonGot(env, filepath.Join(binaries, "got"), "daemon", "status", "--json")
	if err != nil {
		t.Fatalf("daemon status --json: %v\n%s", err, statusOut)
	}
	if !strings.Contains(statusOut, trackerURL) {
		t.Fatalf("daemon status --json = %s, does not name the tracker", statusOut)
	}
	textOut, err := runDaemonGot(env, filepath.Join(binaries, "got"), "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status: %v\n%s", err, textOut)
	}
	if !strings.Contains(textOut, "trackers: "+trackerURL) {
		t.Fatalf("daemon status = %q, does not print the tracker line", textOut)
	}
}

// TestE2ETrackerNoAnnounce is gate 7 in both halves: --no-announce publishes
// with carriers intact but announces nothing, and --offline --tracker stays
// a legal combination that still announces.
func TestE2ETrackerNoAnnounce(t *testing.T) {
	if testing.Short() {
		t.Skip("tracker E2E drives real announces")
	}
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatalf("testtracker: %v", err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "quiet.txt", "silent seeding\n", "quiet commit")

	// Half one: --no-announce. The publication still names the tracker; the
	// process itself never announces.
	silentPointer := filepath.Join(h.root, "silent-pointer.json")
	silent := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", silentPointer,
		"--tracker", tr.URL(), "--no-announce")
	if err := silent.waitForOutput("tracker "+tr.URL(), 60*time.Second); err != nil {
		t.Fatalf("--no-announce publish did not report the tracker line: %v\n%s", err, silent.output())
	}
	var doc struct {
		Trackers [][]string `json:"trackers"`
		Hashes   []struct {
			InfoHash string `json:"infoHash"`
		} `json:"artifacts"`
	}
	loadPointerJSON(t, silentPointer, &doc)
	if len(doc.Trackers) != 1 || doc.Trackers[0][0] != tr.URL() {
		t.Fatalf("pointer trackers = %v, want [[%s]]: --no-announce keeps the carriers", doc.Trackers, tr.URL())
	}
	time.Sleep(4 * time.Second) // long enough for an announce that will never come
	for _, a := range doc.Hashes {
		if evs := tr.Events(a.InfoHash); len(evs) != 0 {
			t.Fatalf("--no-announce still announced %s: %+v", a.InfoHash, evs)
		}
	}
	silent.kill()

	// Half two: --offline --tracker. Offline forbids discovery, not the
	// named tracker endpoint; the publish succeeds and announces.
	onlinePointer := filepath.Join(h.root, "offline-pointer.json")
	online := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"),
		"publish", "--repo", h.repoDir, "--pointer", onlinePointer,
		"--tracker", tr.URL(), "--offline")
	if err := online.waitForOutput("tracker "+tr.URL(), 60*time.Second); err != nil {
		t.Fatalf("--offline --tracker publish did not report the tracker line: %v\n%s", err, online.output())
	}
	var onlineDoc struct {
		Hashes []struct {
			InfoHash string `json:"infoHash"`
		} `json:"artifacts"`
	}
	loadPointerJSON(t, onlinePointer, &onlineDoc)
	if len(onlineDoc.Hashes) == 0 {
		t.Fatal("offline publish produced no artifacts")
	}
	eventually(t, 20*time.Second, "--offline --tracker publish announce", func() bool {
		for _, a := range onlineDoc.Hashes {
			if tr.Started(a.InfoHash) >= 1 {
				return true
			}
		}
		return false
	})
	online.kill()
}

// stripPeers copies a pointer document without its peers list: the exact
// document a consumer gets when the only discovery channel is the tracker.
func stripPeers(t *testing.T, src, dst string) {
	t.Helper()
	var doc map[string]any
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read pointer: %v", err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode pointer: %v", err)
	}
	delete(doc, "peers")
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode pointer: %v", err)
	}
	if err := os.WriteFile(dst, out, 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
}

// loadPointerJSON decodes a pointer document into a test-local view.
func loadPointerJSON(t *testing.T, path string, into any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// runDaemonGot runs one got command with a daemon environment.
func runDaemonGot(env []string, bin string, args ...string) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}
