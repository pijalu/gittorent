// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"testing"

	"github.com/anacrolix/torrent"

	"github.com/pijalu/gittorent/internal/torrentx"
)

// TestParseRateReadsSuffixes proves a cap can be written the way a person writes one.
func TestParseRateReadsSuffixes(t *testing.T) {
	cases := []struct {
		value string
		want  int64
	}{
		{"1024", 1024},
		{"500k", 500 << 10},
		{"2M", 2 << 20},
		{"1G", 1 << 30},
		{" 250K ", 250 << 10},
		{"0", 0},
	}
	for _, tc := range cases {
		got, err := torrentx.ParseRate(tc.value)
		if err != nil {
			t.Fatalf("ParseRate(%q): %v", tc.value, err)
		}
		if got != tc.want {
			t.Fatalf("ParseRate(%q) = %d, want %d", tc.value, got, tc.want)
		}
	}
}

// TestParseRateRejectsNonsense proves a malformed cap fails loudly instead of silently
// meaning "unlimited".
func TestParseRateRejectsNonsense(t *testing.T) {
	for _, value := range []string{"", "fast", "-1", "2x", "k"} {
		if _, err := torrentx.ParseRate(value); err == nil {
			t.Fatalf("ParseRate(%q) was accepted", value)
		}
	}
}

// TestLimitsFromEnvReadsTheServicesVariables proves a unit file can set the caps once:
// the helper and the CLI both inherit the environment.
func TestLimitsFromEnvReadsTheServicesVariables(t *testing.T) {
	t.Setenv(torrentx.EnvMaxUpload, "500k")
	t.Setenv(torrentx.EnvMaxDownload, "1M")
	t.Setenv(torrentx.EnvMaxPeers, "8")
	limits, err := torrentx.LimitsFromEnv()
	if err != nil {
		t.Fatalf("LimitsFromEnv: %v", err)
	}
	if limits.UploadBytesPerSecond != 500<<10 || limits.DownloadBytesPerSecond != 1<<20 ||
		limits.PeersPerTorrent != 8 {
		t.Fatalf("limits %+v, want 500k up, 1M down, 8 peers", limits)
	}
	if limits.Unlimited() {
		t.Fatal("Unlimited reports true for a capped configuration")
	}
}

// TestLimitsFromEnvRejectsAMalformedVariable proves a typo in a unit file is reported, not
// ignored: silently unlimited is the opposite of what the operator asked for.
func TestLimitsFromEnvRejectsAMalformedVariable(t *testing.T) {
	t.Setenv(torrentx.EnvMaxUpload, "lots")
	if _, err := torrentx.LimitsFromEnv(); err == nil {
		t.Fatal("a malformed GOT_MAX_UPLOAD was accepted")
	}
}

// TestApplyInstallsTheCaps proves the limits reach the client configuration, which is the
// only place they can have an effect.
func TestApplyInstallsTheCaps(t *testing.T) {
	cfg := torrent.NewDefaultClientConfig()
	limits := torrentx.Limits{UploadBytesPerSecond: 500 << 10, DownloadBytesPerSecond: 1 << 20, PeersPerTorrent: 7}
	limits.Apply(cfg)
	if got := cfg.UploadRateLimiter.Limit(); got != 500<<10 {
		t.Fatalf("upload limit is %v, want 500k", got)
	}
	if got := cfg.DownloadRateLimiter.Limit(); got != 1<<20 {
		t.Fatalf("download limit is %v, want 1M", got)
	}
	if cfg.EstablishedConnsPerTorrent != 7 {
		t.Fatalf("peer cap is %d, want 7", cfg.EstablishedConnsPerTorrent)
	}
}

// TestApplyLeavesUnsetFieldsAlone proves an absent flag does not accidentally cap anything:
// the library default has to survive, or a laptop seeder would throttle itself.
func TestApplyLeavesUnsetFieldsAlone(t *testing.T) {
	base := torrent.NewDefaultClientConfig()
	beforeUpload, beforePeers := base.UploadRateLimiter.Limit(), base.EstablishedConnsPerTorrent
	cfg := torrent.NewDefaultClientConfig()
	torrentx.Limits{}.Apply(cfg)
	if cfg.UploadRateLimiter.Limit() != beforeUpload {
		t.Fatal("an unset upload cap changed the default")
	}
	if cfg.EstablishedConnsPerTorrent != beforePeers {
		t.Fatal("an unset peer cap changed the default")
	}
}

// TestStringRendersWhatIsCapped proves the header line an operator reads is truthful.
func TestStringRendersWhatIsCapped(t *testing.T) {
	cases := []struct {
		limits torrentx.Limits
		want   string
	}{
		{torrentx.Limits{}, "unlimited"},
		{torrentx.Limits{UploadBytesPerSecond: 500 << 10}, "upload 500k/s"},
		{torrentx.Limits{DownloadBytesPerSecond: 2 << 20, PeersPerTorrent: 4}, "download 2M/s, peers 4/torrent"},
	}
	for _, tc := range cases {
		if got := tc.limits.String(); got != tc.want {
			t.Fatalf("String() = %q, want %q", got, tc.want)
		}
	}
}
