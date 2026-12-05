// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package trackerlist resolves the announce tiers a got process uses. It reads
// explicit files and URLs, refreshes the public ngosang trackers_best list into
// a plain-text cache, and always has an embedded offline fallback.
package trackerlist

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/got/internal/torrentx"
)

const (
	// MaxTrackers bounds one configured list. It leaves room for the embedded
	// trackers_best snapshot and explicit lists while keeping magnet links bounded.
	MaxTrackers = 32
	// MaxBytes bounds a list read from a file, URL, or cache.
	MaxBytes = 256 << 10
)

//go:embed trackers_best.txt
var embedded string

// Embedded returns the bundled trackers_best snapshot as BEP-12 tiers. Each
// non-comment line is one tier, in upstream best-to-worst order.
func Embedded() [][]string {
	tiers, err := Parse([]byte(embedded))
	if err != nil {
		panic(fmt.Sprintf("invalid embedded tracker list: %v", err))
	}
	return tiers
}

// Parse reads the trackerslist text format: blank lines and # comments are
// ignored, each other line is one announce tier, and commas name siblings in
// that tier. URLs are validated and deduplicated without changing their order.
func Parse(data []byte) ([][]string, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("tracker list is %d bytes, limit is %d", len(data), MaxBytes)
	}
	var tiers [][]string
	seen := make(map[string]bool)
	count := 0
	for lineNo, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parsed, err := torrentx.ParseTrackerFlags([]string{line})
		if err != nil {
			return nil, fmt.Errorf("tracker list line %d: %w", lineNo+1, err)
		}
		tier, err := unduplicatedTier(parsed[0], seen, &count)
		if err != nil {
			return nil, err
		}
		if len(tier) > 0 {
			tiers = append(tiers, tier)
		}
	}
	if len(tiers) == 0 {
		return nil, errors.New("tracker list contains no tracker URLs")
	}
	return tiers, nil
}

func unduplicatedTier(trackers []string, seen map[string]bool, count *int) ([]string, error) {
	var tier []string
	for _, tracker := range trackers {
		if seen[tracker] {
			continue
		}
		if *count == MaxTrackers {
			return nil, fmt.Errorf("tracker list has more than %d trackers", MaxTrackers)
		}
		seen[tracker] = true
		*count = *count + 1
		tier = append(tier, tracker)
	}
	return tier, nil
}

// Load reads one explicit file, file: URL, HTTP URL, or HTTPS URL. Explicit
// configuration is strict: an unavailable or invalid source is an error, never
// silently replaced with the public default.
func Load(ctx context.Context, location string, client *http.Client) ([][]string, error) {
	location = strings.TrimSpace(location)
	if location == "" {
		return nil, errors.New("tracker list location is empty")
	}
	parsed, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("parse tracker list location: %w", err)
	}
	var data []byte
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		data, err = readURL(ctx, location, client)
	case "file":
		if parsed.Host != "" && parsed.Host != "localhost" {
			return nil, fmt.Errorf("tracker list file URL %q names a remote host", parsed.Redacted())
		}
		data, err = readFile(filePathFromURL(parsed.Path))
	default:
		if strings.Contains(location, "://") {
			return nil, fmt.Errorf("tracker list URL %q uses unsupported scheme %q; use a file, http:// or https://", parsed.Redacted(), parsed.Scheme)
		}
		data, err = readFile(location)
	}
	if err != nil {
		return nil, err
	}
	tiers, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("tracker list %q: %w", parsed.Redacted(), err)
	}
	return tiers, nil
}

func readFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read tracker list %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("read tracker list %s: not a regular file", path)
	}
	if info.Size() > MaxBytes {
		return nil, fmt.Errorf("tracker list %s is %d bytes, limit is %d", path, info.Size(), MaxBytes)
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read tracker list %s: %w", path, err)
	}
	return data, nil
}

func readURL(ctx context.Context, location string, client *http.Client) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, fmt.Errorf("build tracker list request: %w", err)
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("User-Agent", "got-trackerlist/1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch tracker list: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch tracker list: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read tracker list response: %w", err)
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("tracker list response exceeds %d bytes", MaxBytes)
	}
	return data, nil
}
