// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package trackerlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/torrentx"
)

const (
	// EnvNoTracker disables configured and carrier trackers for a process. It is
	// the environment counterpart of --no-tracker, including for Git's helper.
	EnvNoTracker = "GOT_NO_TRACKER"
	// EnvList is the environment counterpart of --tracker-list.
	EnvList = "GOT_TRACKER_LIST"
	// RefreshInterval matches the upstream list's daily update cadence. A fresh
	// cache avoids a GitHub request in every short-lived Git remote-helper run.
	RefreshInterval = 24 * time.Hour
	refreshTimeout  = 8 * time.Second
)

// DefaultSources are the canonical trackers_best URL followed by the two
// mirrors advertised by ngosang/trackerslist itself.
var DefaultSources = []string{
	"https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_best.txt",
	"https://ngosang.github.io/trackerslist/trackers_best.txt",
	"https://cdn.jsdelivr.net/gh/ngosang/trackerslist@master/trackers_best.txt",
}

// Selection describes a resolved tracker set. Warning reports a failed default
// refresh after a usable cached or embedded fallback was selected; it is not an
// operational failure and callers may log it without aborting the transfer.
type Selection struct {
	Tiers    [][]string
	Source   string
	Warning  error
	Disabled bool
}

type contextKey struct{}

// WithTiers pins an explicit process configuration in ctx. Presence is
// significant even when tiers is nil: the daemon uses this to make its pull jobs
// inherit --no-tracker instead of silently falling back to public defaults.
func WithTiers(ctx context.Context, tiers [][]string) context.Context {
	return context.WithValue(ctx, contextKey{}, cloneTiers(tiers))
}

// Resolve applies context override, environment, explicit list, refreshed
// default order. GOT_TRACKERS remains the explicit environment tier surface;
// newlines separate tiers there so command-line flags can cross a process fork.
func Resolve(ctx context.Context, cacheRoot string) (Selection, error) {
	if tiers, ok := ctx.Value(contextKey{}).([][]string); ok {
		return Selection{Tiers: cloneTiers(tiers), Source: "configured", Disabled: len(tiers) == 0}, nil
	}
	disabled, err := envBool(EnvNoTracker)
	if err != nil {
		return Selection{}, err
	}
	if disabled {
		return Selection{Source: "disabled", Disabled: true}, nil
	}
	if raw := strings.TrimSpace(os.Getenv(torrentx.EnvTrackers)); raw != "" {
		tiers, err := torrentx.TrackerTiersFromEnv()
		return Selection{Tiers: tiers, Source: "environment"}, err
	}
	if location := strings.TrimSpace(os.Getenv(EnvList)); location != "" {
		tiers, err := Load(ctx, location, nil)
		return Selection{Tiers: tiers, Source: location}, err
	}
	return defaultSelection(ctx, cacheRoot, refreshOptions{})
}

// Disabled reports whether the environment explicitly disables trackers. It
// lets locator validation make the offline/no-peer/no-tracker refusal before a
// transfer starts, without fetching the default list first.
func Disabled() (bool, error) { return envBool(EnvNoTracker) }

func envBool(name string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "", "0", "false", "off", "no":
		return false, nil
	case "1", "true", "on", "yes":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 0 or 1", name)
	}
}

type refreshOptions struct {
	client  *http.Client
	sources []string
	now     func() time.Time
	maxAge  time.Duration
}

type cacheMetadata struct {
	FetchedAt time.Time `json:"fetchedAt"`
	Source    string    `json:"source"`
}

func cachePaths(root string) (string, string) {
	dir := filepath.Join(root, "trackers")
	return filepath.Join(dir, "best.txt"), filepath.Join(dir, "best.json")
}

func defaultSelection(ctx context.Context, root string, opts refreshOptions) (Selection, error) {
	if root == "" {
		return Selection{}, errors.New("default tracker list needs a cache root")
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	if opts.maxAge <= 0 {
		opts.maxAge = RefreshInterval
	}
	if len(opts.sources) == 0 {
		opts.sources = DefaultSources
	}
	textPath, metadataPath := cachePaths(root)
	cached, cachedSource, cachedOK := readCache(textPath, metadataPath)
	age := opts.now().Sub(cachedSource.FetchedAt)
	if cachedOK && age >= 0 && age < opts.maxAge {
		return Selection{Tiers: cached, Source: textPath}, nil
	}

	refreshCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	var failures []string
	for _, source := range opts.sources {
		tiers, err := Load(refreshCtx, source, opts.client)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", source, err))
			continue
		}
		warning := writeCache(textPath, metadataPath, tiers, source, opts.now())
		return Selection{Tiers: tiers, Source: source, Warning: warning}, nil
	}
	warning := fmt.Errorf("refresh default tracker list: %s", strings.Join(failures, "; "))
	if cachedOK {
		return Selection{Tiers: cached, Source: textPath, Warning: warning}, nil
	}
	return Selection{Tiers: Embedded(), Source: "embedded", Warning: warning}, nil
}

func readCache(textPath, metadataPath string) ([][]string, cacheMetadata, bool) {
	data, err := os.ReadFile(textPath)
	if err != nil {
		return nil, cacheMetadata{}, false
	}
	tiers, err := Parse(data)
	if err != nil {
		return nil, cacheMetadata{}, false
	}
	raw, err := os.ReadFile(metadataPath)
	if err != nil {
		return nil, cacheMetadata{}, false
	}
	var metadata cacheMetadata
	if json.Unmarshal(raw, &metadata) != nil || metadata.FetchedAt.IsZero() {
		return nil, cacheMetadata{}, false
	}
	return tiers, metadata, true
}

func writeCache(textPath, metadataPath string, tiers [][]string, source string, now time.Time) error {
	var text strings.Builder
	for _, tier := range tiers {
		text.WriteString(strings.Join(tier, ","))
		text.WriteString("\n\n")
	}
	if err := os.MkdirAll(filepath.Dir(textPath), 0o700); err != nil {
		return fmt.Errorf("create tracker list cache: %w", err)
	}
	if err := fsx.WriteFileAtomic(textPath, []byte(text.String()), 0o600); err != nil {
		return fmt.Errorf("write tracker list cache: %w", err)
	}
	metadata, err := json.MarshalIndent(cacheMetadata{FetchedAt: now, Source: source}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode tracker list metadata: %w", err)
	}
	if err := fsx.WriteFileAtomic(metadataPath, append(metadata, '\n'), 0o600); err != nil {
		return fmt.Errorf("write tracker list metadata: %w", err)
	}
	return nil
}

func cloneTiers(tiers [][]string) [][]string {
	if tiers == nil {
		return nil
	}
	out := make([][]string, len(tiers))
	for i := range tiers {
		out[i] = append([]string(nil), tiers[i]...)
	}
	return out
}
