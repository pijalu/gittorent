// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

// This file answers one question: how much of the host may a seeder consume? A publisher
// that cannot say "serve this, but do not saturate my link" cannot be left running on a
// shared or metered connection, so the limits are part of the client configuration rather
// than something the library decides by default (unlimited).

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"
)

// Environment variables that bound what a seeder consumes. They exist as well as flags
// because a service unit sets them once, and because the remote helper inherits them.
const (
	EnvMaxUpload   = "GOT_MAX_UPLOAD"
	EnvMaxDownload = "GOT_MAX_DOWNLOAD"
	EnvMaxPeers    = "GOT_MAX_PEERS"
)

// Limits are the resource bounds one client runs under. A zero field means "unlimited",
// which is the library default and the right answer for a laptop seeding a small
// repository.
type Limits struct {
	// UploadBytesPerSecond caps what this node sends. Zero means no cap.
	UploadBytesPerSecond int64
	// DownloadBytesPerSecond caps what this node receives. Zero means no cap.
	DownloadBytesPerSecond int64
	// PeersPerTorrent caps established connections for one torrent. Zero means the
	// library default.
	PeersPerTorrent int
}

// Unlimited reports whether nothing is capped, so a caller can say so instead of printing
// a wall of zeroes.
func (l Limits) Unlimited() bool {
	return l.UploadBytesPerSecond == 0 && l.DownloadBytesPerSecond == 0 && l.PeersPerTorrent == 0
}

// String renders the limits the way the headers print them.
func (l Limits) String() string {
	if l.Unlimited() {
		return "unlimited"
	}
	parts := make([]string, 0, 3)
	if l.UploadBytesPerSecond > 0 {
		parts = append(parts, "upload "+FormatRate(l.UploadBytesPerSecond))
	}
	if l.DownloadBytesPerSecond > 0 {
		parts = append(parts, "download "+FormatRate(l.DownloadBytesPerSecond))
	}
	if l.PeersPerTorrent > 0 {
		parts = append(parts, "peers "+strconv.Itoa(l.PeersPerTorrent)+"/torrent")
	}
	return strings.Join(parts, ", ")
}

// LimitsFromEnv reads the limits a process was started with. Flags win over the
// environment, so the caller applies its own values on top.
func LimitsFromEnv() (Limits, error) {
	var limits Limits
	var err error
	if limits.UploadBytesPerSecond, err = envRate(EnvMaxUpload); err != nil {
		return Limits{}, err
	}
	if limits.DownloadBytesPerSecond, err = envRate(EnvMaxDownload); err != nil {
		return Limits{}, err
	}
	if limits.PeersPerTorrent, err = envCount(EnvMaxPeers); err != nil {
		return Limits{}, err
	}
	return limits, nil
}

// envRate reads one rate variable.
func envRate(name string) (int64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, nil
	}
	return ParseRate(value)
}

// envCount reads one count variable.
func envCount(name string) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return 0, nil
	}
	return ParseCount(value)
}

// ParseRate reads a byte rate as a plain number or with a binary suffix: 500k, 2M, 1G.
// Suffixes are powers of 1024, because that is what "kilobyte per second" means to a user
// reading a router's counters.
func ParseRate(value string) (int64, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, fmt.Errorf("rate is empty: give bytes per second, optionally with a k/M/G suffix")
	}
	multiplier := int64(1)
	switch text[len(text)-1] {
	case 'k', 'K':
		multiplier, text = 1<<10, text[:len(text)-1]
	case 'm', 'M':
		multiplier, text = 1<<20, text[:len(text)-1]
	case 'g', 'G':
		multiplier, text = 1<<30, text[:len(text)-1]
	}
	number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("rate %q: give bytes per second, optionally with a k/M/G suffix", value)
	}
	if number < 0 {
		return 0, fmt.Errorf("rate %q is negative", value)
	}
	return number * multiplier, nil
}

// ParseCount reads a positive peer count.
func ParseCount(value string) (int, error) {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("peer count %q: give a whole number", value)
	}
	if number < 0 {
		return 0, fmt.Errorf("peer count %q is negative", value)
	}
	return number, nil
}

// FormatRate renders bytes per second for a header line.
func FormatRate(bytesPerSecond int64) string {
	switch {
	case bytesPerSecond >= 1<<30:
		return fmt.Sprintf("%gG/s", float64(bytesPerSecond)/float64(int64(1)<<30))
	case bytesPerSecond >= 1<<20:
		return fmt.Sprintf("%gM/s", float64(bytesPerSecond)/float64(int64(1)<<20))
	case bytesPerSecond >= 1<<10:
		return fmt.Sprintf("%gk/s", float64(bytesPerSecond)/float64(int64(1)<<10))
	default:
		return fmt.Sprintf("%dB/s", bytesPerSecond)
	}
}

// Apply installs the caps on a client configuration. An unset field leaves the library
// default in place, so "no flag" really means "no cap".
func (l Limits) Apply(cfg *torrent.ClientConfig) {
	if l.UploadBytesPerSecond > 0 {
		cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(l.UploadBytesPerSecond), burstFor(l.UploadBytesPerSecond))
	}
	if l.DownloadBytesPerSecond > 0 {
		cfg.DownloadRateLimiter = rate.NewLimiter(rate.Limit(l.DownloadBytesPerSecond), burstFor(l.DownloadBytesPerSecond))
	}
	if l.PeersPerTorrent > 0 {
		cfg.EstablishedConnsPerTorrent = l.PeersPerTorrent
	}
}

// burstFor allows one 100 ms burst at the configured rate, with a floor of one chunk so a
// very small cap still makes progress.
func burstFor(bytesPerSecond int64) int {
	burst := int(bytesPerSecond / 10)
	if burst < 16<<10 {
		burst = 16 << 10
	}
	return burst
}
