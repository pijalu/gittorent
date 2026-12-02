// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// TestValidateTrackerURL pins the announce URL grammar: the three schemes
// full clients accept, and a refusal with the remedy for everything else.
func TestValidateTrackerURL(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		valid bool
		want  string // substring of the refusal message
	}{
		{name: "http", raw: "http://tracker.example:6969/announce", valid: true},
		{name: "https", raw: "https://tracker.example/announce", valid: true},
		{name: "udp", raw: "udp://tracker.example:6969/announce", valid: true},
		{name: "spaces trimmed", raw: "  http://tracker.example/announce  ", valid: true},
		{name: "empty", raw: "   ", want: "tracker URL is empty"},
		{name: "no scheme", raw: "tracker.example/announce", want: "has no scheme"},
		{name: "no host", raw: "http:///announce", want: "names no host"},
		{name: "websocket", raw: "ws://tracker.example/announce", want: "websocket webseed"},
		{name: "secure websocket", raw: "wss://tracker.example/announce", want: "websocket webseed"},
		{name: "ftp", raw: "ftp://tracker.example/pub", want: "unsupported scheme"},
		{name: "magnet", raw: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", want: "unsupported scheme"},
		{name: "too long", raw: "http://tracker.example/" + strings.Repeat("a", 600), want: "limit is"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := torrentx.ValidateTrackerURL(tc.raw)
			if tc.valid {
				if err != nil {
					t.Fatalf("ValidateTrackerURL(%q): %v", tc.raw, err)
				}
				if got != strings.TrimSpace(tc.raw) {
					t.Fatalf("ValidateTrackerURL(%q) = %q, want it trimmed", tc.raw, got)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateTrackerURL(%q) accepted an invalid URL", tc.raw)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateTrackerURL(%q) error = %q, want it to mention %q", tc.raw, err, tc.want)
			}
		})
	}
}

// TestParseTrackerFlags pins the flag grammar: one occurrence is one tier,
// commas split URLs within a tier, order is preserved, every URL is checked.
func TestParseTrackerFlags(t *testing.T) {
	a := "http://a.example/announce"
	b := "udp://b.example:6969/announce"
	c := "https://c.example/announce"
	cases := []struct {
		name   string
		values []string
		want   [][]string
	}{
		{name: "none", values: nil, want: nil},
		{name: "one tier one url", values: []string{a}, want: [][]string{{a}}},
		{name: "commas within one tier", values: []string{a + "," + b}, want: [][]string{{a, b}}},
		{name: "two flags are two tiers", values: []string{a, b}, want: [][]string{{a}, {b}}},
		{name: "flag and comma mixed", values: []string{a, b + "," + c}, want: [][]string{{a}, {b, c}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := torrentx.ParseTrackerFlags(tc.values)
			if err != nil {
				t.Fatalf("ParseTrackerFlags(%q): %v", tc.values, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("ParseTrackerFlags(%q) = %v, want %v", tc.values, got, tc.want)
			}
			for i := range got {
				if strings.Join(got[i], "|") != strings.Join(tc.want[i], "|") {
					t.Fatalf("tier %d = %v, want %v", i+1, got[i], tc.want[i])
				}
			}
		})
	}
	// Invalid input is refused with the offending occurrence numbered.
	if _, err := torrentx.ParseTrackerFlags([]string{a, "ftp://old.example/pub"}); err == nil {
		t.Fatal("ParseTrackerFlags accepted an ftp tracker")
	} else if !strings.Contains(err.Error(), "tracker 2") {
		t.Fatalf("error = %q, want the offending occurrence numbered", err)
	}
	// A flag that is only commas is an empty tier, not a silent drop.
	if _, err := torrentx.ParseTrackerFlags([]string{",,"}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("ParseTrackerFlags(%q) error = %v, want an empty tier refusal", ",,", err)
	}
}

// TestTrackerTiersFromEnv pins the environment form: comma-separated, one
// tier, unset or blank means none.
func TestTrackerTiersFromEnv(t *testing.T) {
	if got, err := torrentx.TrackerTiersFromEnv(); err != nil || got != nil {
		t.Fatalf("unset environment = %v, %v; want nil, nil", got, err)
	}
	t.Setenv(torrentx.EnvTrackers, "   ")
	if got, err := torrentx.TrackerTiersFromEnv(); err != nil || got != nil {
		t.Fatalf("blank value = %v, %v; want nil, nil", got, err)
	}
	t.Setenv(torrentx.EnvTrackers, "http://a.example/announce,udp://b.example:6969/announce")
	got, err := torrentx.TrackerTiersFromEnv()
	if err != nil {
		t.Fatalf("TrackerTiersFromEnv: %v", err)
	}
	if len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("TrackerTiersFromEnv = %v, want one tier with two URLs", got)
	}
	t.Setenv(torrentx.EnvTrackers, "not-a-url")
	if _, err := torrentx.TrackerTiersFromEnv(); err == nil {
		t.Fatal("TrackerTiersFromEnv accepted an invalid URL")
	}
}

// TestPeerAnnounceSwitches pins the client-config contract of plan/tracker.md
// §3: loopback peers never announce, configured trackers turn announcing on,
// and NoAnnounce outranks every carrier. The switch has no other externally
// visible effect, so it is observed directly, like the peer cap is.
func TestPeerAnnounceSwitches(t *testing.T) {
	root := t.TempDir()
	tracker := [][]string{{"http://127.0.0.1:6969/announce"}}
	cases := []struct {
		name    string
		cfg     torrentx.PeerConfig
		enabled bool
	}{
		{name: "loopback default", cfg: torrentx.PeerConfig{DataDir: filepath.Join(root, "plain")}},
		{name: "trackers enable", cfg: torrentx.PeerConfig{DataDir: filepath.Join(root, "t"), Trackers: tracker}, enabled: true},
		{name: "no-announce outranks", cfg: torrentx.PeerConfig{DataDir: filepath.Join(root, "na"), Trackers: tracker, NoAnnounce: true}},
		{name: "no-announce alone", cfg: torrentx.PeerConfig{DataDir: filepath.Join(root, "na2"), NoAnnounce: true}},
		{name: "public announces carriers", cfg: torrentx.PeerConfig{DataDir: filepath.Join(root, "pub"), Public: true}, enabled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			peer, err := torrentx.OpenPeer(tc.cfg)
			if err != nil {
				t.Fatalf("OpenPeer: %v", err)
			}
			defer peer.Close()
			if got := peer.TrackersEnabled(); got != tc.enabled {
				t.Fatalf("TrackersEnabled = %v, want %v", got, tc.enabled)
			}
		})
	}
}

// stageInDir stages one bundle without trackers and returns its descriptor
// plus the staging directory, so Hold-style tests can point a peer at bytes
// it did not write itself.
func stageInDir(t *testing.T, root string, size int) (artifact.Descriptor, *artifact.Dir) {
	t.Helper()
	srcPath := filepath.Join(root, "repo.bundle")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i * 17) % 253)
	}
	if err := os.WriteFile(srcPath, data, 0o600); err != nil {
		t.Fatalf("write source bundle: %v", err)
	}
	staging, err := artifact.NewDir(filepath.Join(root, "stage"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	desc, err := staging.Ingest(srcPath, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return desc, staging
}

// TestConfiguredTrackersMergeIntoMountedTorrents is the unit half of gate 2:
// a peer configured with --tracker mounts a trackerless metainfo and the
// runtime announce list gains the configured tier, which is what the
// TrackerAnnouncing gauge counts. The same torrent mounted by a trackerless
// peer stays at zero; a metainfo that carries its own trackers counts even on
// a trackerless peer.
func TestConfiguredTrackersMergeIntoMountedTorrents(t *testing.T) {
	root := t.TempDir()
	desc, staging := stageInDir(t, root, 4096)

	tracker := "http://tracker.example:6969/announce"
	// A seeder with a configured tracker: the merge happens at mount time, no
	// network involved.
	seeder, err := torrentx.SeedWithLimits(context.Background(), staging.Path(), "127.0.0.1:0",
		torrentx.Limits{}, [][]string{{tracker}}, false, desc.Metainfo)
	if err != nil {
		t.Fatalf("SeedWithLimits: %v", err)
	}
	defer seeder.Close()
	if n := seeder.TrackerAnnouncing(); n != 1 {
		t.Fatalf("TrackerAnnouncing = %d, want 1 (configured tier merged into the mounted torrent)", n)
	}

	// The same metainfo on a trackerless peer counts nothing.
	quiet, err := torrentx.OpenPeer(torrentx.PeerConfig{DataDir: filepath.Join(root, "quiet")})
	if err != nil {
		t.Fatalf("OpenPeer quiet: %v", err)
	}
	defer quiet.Close()
	if _, err := quiet.HoldIn(context.Background(), staging.Path(), desc.Metainfo); err != nil {
		t.Fatalf("HoldIn trackerless: %v", err)
	}
	if n := quiet.TrackerAnnouncing(); n != 0 {
		t.Fatalf("trackerless peer TrackerAnnouncing = %d, want 0", n)
	}

	// A metainfo that names its own tracker counts too: carriers apply to
	// their own torrent (§3). The peer carries a configured tracker only so
	// announcing is on and the gauge is live — the count is of torrents, not
	// of URL sources.
	tracked, err := artifact.NewDir(filepath.Join(root, "tracked"))
	if err != nil {
		t.Fatalf("NewDir tracked: %v", err)
	}
	trackedDesc, err := tracked.IngestWithTrackers(filepath.Join(root, "repo.bundle"), "got-1.bundle", []string{tracker})
	if err != nil {
		t.Fatalf("IngestWithTrackers: %v", err)
	}
	carrierPeer, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:  filepath.Join(root, "carrier"),
		Trackers: [][]string{{tracker}},
	})
	if err != nil {
		t.Fatalf("OpenPeer carrier: %v", err)
	}
	defer carrierPeer.Close()
	if _, err := carrierPeer.HoldIn(context.Background(), tracked.Path(), trackedDesc.Metainfo); err != nil {
		t.Fatalf("HoldIn carrier: %v", err)
	}
	if n := carrierPeer.TrackerAnnouncing(); n != 1 {
		t.Fatalf("carrier metainfo TrackerAnnouncing = %d, want 1", n)
	}
}

// TestFetchMergesTransferTrackers covers the per-transfer half of the merge
// (the magnet tr= shape): FetchSpec.Trackers join a specific torrent, not the
// whole peer. The trackers are unusable on purpose — announce failures are
// hints, never transfer errors.
func TestFetchMergesTransferTrackers(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	desc, seeder := stageAndSeed(t, ctx, root, artifact.PieceLength+512)

	// The consumer announces too (an unusable tracker turns announcing on);
	// the transfer tier joins the torrent on top of the peer's own.
	consumer, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:  filepath.Join(root, "consumer"),
		Trackers: [][]string{{"http://127.0.0.1:1/announce"}},
	})
	if err != nil {
		t.Fatalf("OpenPeer: %v", err)
	}
	defer consumer.Close()
	_, err = consumer.Fetch(ctx, torrentx.FetchSpec{
		Metainfo:   desc.Metainfo,
		Peers:      seeder.Addrs(),
		WantSHA256: desc.SHA256,
		Trackers:   [][]string{{"udp://blackhole.invalid:6969/announce"}},
		Timeout:    60 * time.Second,
	})
	if err != nil {
		t.Fatalf("fetch with unusable trackers: %v", err)
	}
	if n := consumer.TrackerAnnouncing(); n != 1 {
		t.Fatalf("TrackerAnnouncing = %d, want 1 (transfer tiers merged into the fetched torrent)", n)
	}
}

// TestNoAnnounceSilencesTheGauge pins the §3 split at the statistics
// surface: --no-announce keeps the carriers (the pointer and metainfo on
// disk still name the trackers) while the process announces to nothing — so
// the TrackerAnnouncing gauge reads zero and the announce switch is off.
func TestNoAnnounceSilencesTheGauge(t *testing.T) {
	root := t.TempDir()
	desc, staging := stageInDir(t, root, 4096)
	tracker := [][]string{{"http://tracker.example:6969/announce"}}
	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:    filepath.Join(root, "silent"),
		Trackers:   tracker,
		NoAnnounce: true,
	})
	if err != nil {
		t.Fatalf("OpenPeer: %v", err)
	}
	defer peer.Close()
	if peer.TrackersEnabled() {
		t.Fatal("--no-announce left announcing on")
	}
	if _, err := peer.HoldIn(context.Background(), staging.Path(), desc.Metainfo); err != nil {
		t.Fatalf("HoldIn: %v", err)
	}
	if n := peer.TrackerAnnouncing(); n != 0 {
		t.Fatalf("TrackerAnnouncing = %d, want 0: the gauge measures announcing, not carriers", n)
	}
	if hashes := peer.Hashes(); len(hashes) != 1 {
		t.Fatalf("mounted torrents = %v, want the held one", hashes)
	}
}

// TestValidateTrackerURLInMetainfoRoundTrip is gate 1 at the artifact level,
// run from here because the torrent client is what consumes the bytes: a
// metainfo rewritten with trackers keeps the exact info dict, so both forms
// mount as the same torrent. The trackerless form is unchanged on a no-op
// rewrite.
func TestValidateTrackerURLInMetainfoRoundTrip(t *testing.T) {
	root := t.TempDir()
	desc, staging := stageInDir(t, root, 4096)
	tracker := "http://tracker.example:6969/announce"
	rewritten, err := artifact.ReAnnounce(desc.Metainfo, []string{tracker})
	if err != nil {
		t.Fatalf("ReAnnounce: %v", err)
	}
	if bytes.Equal(rewritten, desc.Metainfo) {
		t.Fatal("ReAnnounce returned the input unchanged; announce-list is missing")
	}
	if _, err := artifact.Parse(rewritten); err != nil {
		t.Fatalf("Parse rewritten: %v", err)
	}
	// The rewritten bytes mount like any metainfo: a peer that holds the
	// artifact under the rewritten announce list serves the same torrent.
	// The peer announces (a configured tracker), so the gauge sees the
	// rewritten announce-list.
	holder, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:  filepath.Join(root, "holder"),
		Trackers: [][]string{{tracker}},
	})
	if err != nil {
		t.Fatalf("OpenPeer holder: %v", err)
	}
	defer holder.Close()
	if _, err := holder.HoldIn(context.Background(), staging.Path(), rewritten); err != nil {
		t.Fatalf("a rewritten metainfo did not mount: %v", err)
	}
	if n := holder.TrackerAnnouncing(); n != 1 {
		t.Fatalf("rewritten metainfo TrackerAnnouncing = %d, want 1", n)
	}
	// A no-op rewrite (no trackers) is byte-identical, so serving code can
	// call it unconditionally.
	if noop, err := artifact.ReAnnounce(desc.Metainfo, nil); err != nil {
		t.Fatalf("ReAnnounce no-op: %v", err)
	} else if !bytes.Equal(noop, desc.Metainfo) {
		t.Fatal("ReAnnounce with no trackers changed the metainfo")
	}
}
