// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/testtracker"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

type trackerPointer struct {
	Magnet   string     `json:"magnet"`
	Trackers [][]string `json:"trackers"`
	Hashes   []struct {
		InfoHash string `json:"infoHash"`
		Torrent  string `json:"torrent"`
	} `json:"artifacts"`
}

// TestE2EDefaultTrackerCacheAndNoTrackerSwitch exercises the real CLI without
// Internet access: a fresh cache supplies the default, and --no-tracker both
// strips a reused publication's carriers and suppresses its announces.
func TestE2EDefaultTrackerCacheAndNoTrackerSwitch(t *testing.T) {
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "default.txt", "default tracker\n", "default tracker commit")
	writeFreshTrackerCache(t, h.cache, tr.URL())
	env := envWith(h.gitEnv(), "GOT_NO_TRACKER=0", "GOT_TRACKERS=", "GOT_TRACKER_LIST=")

	publisher := startCLIPublish(t, env, h)
	var published trackerPointer
	loadPointerJSON(t, h.pointer, &published)
	published.Magnet = outputValue(publisher.output(), "magnet ")
	assertOnlyTracker(t, published, h.torrent, tr.URL())
	eventually(t, 20*time.Second, "default cached tracker announce", func() bool {
		return len(published.Hashes) > 0 && tr.Started(published.Hashes[0].InfoHash) > 0
	})
	publisher.kill()
	before := eventCounts(tr, published)

	quiet := startCLIPublish(t, env, h, "--no-tracker")
	var stripped trackerPointer
	loadPointerJSON(t, h.pointer, &stripped)
	stripped.Magnet = outputValue(quiet.output(), "magnet ")
	assertOnlyTracker(t, stripped, h.torrent, "")
	assertReusedChunksTrackerless(t, h.pointer, published, stripped)
	time.Sleep(2 * time.Second)
	after := eventCounts(tr, published)
	for hash, count := range before {
		if after[hash] != count {
			t.Fatalf("--no-tracker announced %s: events before=%d after=%d", hash, count, after[hash])
		}
	}
	quiet.kill()
}

// TestE2ETrackerListFileOverridesDefaultCache proves the explicit list wins
// over both the inherited test kill-switch and a different fresh default.
func TestE2ETrackerListFileOverridesDefaultCache(t *testing.T) {
	fromList, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer fromList.Close()
	fromDefault, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer fromDefault.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "list.txt", "explicit tracker list\n", "tracker list commit")
	writeFreshTrackerCache(t, h.cache, fromDefault.URL())
	list := filepath.Join(h.root, "trackers.txt")
	if err := os.WriteFile(list, []byte("# explicit list\n"+fromList.URL()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := envWith(h.gitEnv(), "GOT_NO_TRACKER=1")
	publisher := startCLIPublish(t, env, h, "--tracker-list", list)
	var published trackerPointer
	loadPointerJSON(t, h.pointer, &published)
	published.Magnet = outputValue(publisher.output(), "magnet ")
	assertOnlyTracker(t, published, h.torrent, fromList.URL())
	eventually(t, 20*time.Second, "--tracker-list announce", func() bool {
		return len(published.Hashes) > 0 && fromList.Started(published.Hashes[0].InfoHash) > 0
	})
	if got := fromDefault.Swarms(); len(got) != 0 {
		t.Fatalf("default tracker used despite --tracker-list: %v", got)
	}
	publisher.kill()
}

// TestE2EFetchExactMetainfoTrackersWithDHTOff removes every peer hint from a
// magnet. Tracker discovery must find the publisher for metadata and data; the
// exact metainfo's announce-list remains available to the downstream transfer.
func TestE2EFetchExactMetainfoTrackersWithDHTOff(t *testing.T) {
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	h := newHarness(t)
	gittest.Commit(t, h.repoDir, "metainfo.txt", "tracker-only magnet\n", "tracker-only commit")
	result := h.publishTrackers(t, tr.URL())
	link, err := url.Parse(result.Magnet)
	if err != nil {
		t.Fatal(err)
	}
	query := link.Query()
	query.Del("x.pe")
	link.RawQuery = query.Encode()
	cloneDir := filepath.Join(h.root, "metainfo-clone")
	env := envWith(h.gitEnv(), "GOT_NO_TRACKER=0", "GOT_FETCH_TIMEOUT=60s")
	out, err := runGot(t, env, "clone", "--offline", "--tracker", tr.URL(), "--magnet", link.String(), cloneDir)
	if err != nil {
		t.Fatalf("tracker-only exact metainfo clone: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "metainfo.txt")); err != nil {
		t.Fatalf("tracker-only exact metainfo clone did not check out content: %v", err)
	}
}

func assertReusedChunksTrackerless(t *testing.T, pointerPath string, before, after trackerPointer) {
	t.Helper()
	if len(after.Hashes) == 0 || len(after.Hashes) != len(before.Hashes) {
		t.Fatalf("reused artifact sets differ: before=%d after=%d", len(before.Hashes), len(after.Hashes))
	}
	for i, artifact := range after.Hashes {
		if artifact.InfoHash != before.Hashes[i].InfoHash {
			t.Fatalf("artifact %d was not reused: before=%s after=%s", i, before.Hashes[i].InfoHash, artifact.InfoHash)
		}
		torrentPath := artifact.Torrent
		if !filepath.IsAbs(torrentPath) {
			torrentPath = filepath.Join(filepath.Dir(pointerPath), torrentPath)
		}
		data, err := os.ReadFile(torrentPath)
		if err != nil {
			t.Fatal(err)
		}
		meta := torrentfile.File{Metainfo: data}
		if got := meta.Trackers(); len(got) != 0 {
			t.Fatalf("--no-tracker left reused chunk %s trackers: %v", artifact.InfoHash, got)
		}
	}
}

func startCLIPublish(t *testing.T, env []string, h *harness, extra ...string) *process {
	t.Helper()
	args := []string{"publish", "--repo", h.repoDir, "--pointer", h.pointer, "--torrent", h.torrent, "--offline"}
	args = append(args, extra...)
	p := startProcess(t, env, filepath.Join(binaries, "got"), args...)
	if err := p.waitForOutput("magnet ", 60*time.Second); err != nil {
		p.kill()
		t.Fatalf("CLI publish: %v\n%s", err, p.output())
	}
	return p
}

func writeFreshTrackerCache(t *testing.T, cache, trackerURL string) {
	t.Helper()
	dir := filepath.Join(cache, "trackers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "best.txt"), []byte(trackerURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(struct {
		FetchedAt time.Time `json:"fetchedAt"`
		Source    string    `json:"source"`
	}{FetchedAt: time.Now(), Source: "e2e fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "best.json"), metadata, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertOnlyTracker(t *testing.T, doc trackerPointer, torrentPath, want string) {
	t.Helper()
	var wantTiers [][]string
	if want != "" {
		wantTiers = [][]string{{want}}
	}
	if !equalTiers(doc.Trackers, wantTiers) {
		t.Fatalf("pointer trackers = %v, want %v", doc.Trackers, wantTiers)
	}
	link, err := url.Parse(doc.Magnet)
	if err != nil {
		t.Fatal(err)
	}
	var wantFlat []string
	if want != "" {
		wantFlat = []string{want}
	}
	if got := link.Query()["tr"]; !equalStrings(got, wantFlat) {
		t.Fatalf("magnet trackers = %v, want %v", got, wantFlat)
	}
	meta, err := torrentfile.Read(torrentPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := meta.Trackers(); !equalStrings(got, wantFlat) {
		t.Fatalf("metainfo trackers = %v, want %v", got, wantFlat)
	}
}

func outputValue(output, prefix string) string {
	for _, line := range strings.Split(output, "\n") {
		if value, ok := strings.CutPrefix(line, prefix); ok {
			return value
		}
	}
	return ""
}

func eventCounts(tr *testtracker.Recorder, doc trackerPointer) map[string]int {
	counts := make(map[string]int, len(doc.Hashes))
	for _, artifact := range doc.Hashes {
		counts[artifact.InfoHash] = len(tr.Events(artifact.InfoHash))
	}
	return counts
}

func equalTiers(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalStrings(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
