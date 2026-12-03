// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// This file decides which announce URLs a got client will act on. A tracker is
// a named endpoint, not a discovery mechanism: configuring one does not weaken
// the trackerless promise, it only adds availability hints a publisher chose.
// Everything here mirrors what other clients accept — http, https and udp
// trackers — and what they refuse, so a URL that parses here announces there.

// MaxTrackerURLBytes bounds one announce URL read from any carrier (flag, env,
// magnet, pointer). Real tracker URLs are far shorter; the bound only stops an
// absurd value from travelling through state files and logs.
const MaxTrackerURLBytes = 512

// EnvTrackers names the environment variable that carries tracker URLs for
// every got process, the same surface GOT_PEERS uses for peer hints. Commas
// inside one line form a single announce tier; newlines separate tiers.
const EnvTrackers = "GOT_TRACKERS"

// ParseTrackerFlags parses repeated --tracker values. Each value is one tier
// (BEP 12); commas split URLs within a tier, matching intermodal's
// --announce-tier grammar in reverse. Every URL is validated; the returned
// tiers keep flag order.
func ParseTrackerFlags(values []string) ([][]string, error) {
	tiers := make([][]string, 0, len(values))
	for i, value := range values {
		tier := make([]string, 0, 2)
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			validated, err := ValidateTrackerURL(part)
			if err != nil {
				return nil, fmt.Errorf("tracker %d: %w", i+1, err)
			}
			tier = append(tier, validated)
		}
		if len(tier) == 0 {
			return nil, fmt.Errorf("tracker tier %d is empty", i+1)
		}
		tiers = append(tiers, tier)
	}
	return tiers, nil
}

// TrackerTiersFromEnv reads EnvTrackers. An unset variable yields nil tiers and
// no error; a set but invalid value is a configuration error the caller
// surfaces like any other bad setting. Newlines separate tiers so repeated
// --tracker flags survive a transition through a child process environment.
func TrackerTiersFromEnv() ([][]string, error) {
	raw := os.Getenv(EnvTrackers)
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return ParseTrackerFlags(strings.Split(raw, "\n"))
}

// ValidateTrackerURL accepts an announce URL got will merge into torrents and
// returns it trimmed. Schemes outside http, https and udp are refused with the
// remedy in the message, mirroring what full clients accept (transmission
// accepts the same three; a ws:// webseed is not a tracker and is answered by
// the separate webseed surface, which v1 does not have).
func ValidateTrackerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("tracker URL is empty")
	}
	if len(trimmed) > MaxTrackerURLBytes {
		return "", fmt.Errorf("tracker URL is %d bytes, limit is %d", len(trimmed), MaxTrackerURLBytes)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("tracker URL %q does not parse: %v", trimmed, err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "udp":
	case "ws", "wss":
		return "", fmt.Errorf("tracker URL %q is a websocket webseed; trackers are http://, https:// or udp://", trimmed)
	case "":
		return "", fmt.Errorf("tracker URL %q has no scheme; use http://, https:// or udp://", trimmed)
	default:
		return "", fmt.Errorf("tracker URL %q uses unsupported scheme %q; use http://, https:// or udp://",
			trimmed, parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("tracker URL %q names no host", trimmed)
	}
	return trimmed, nil
}

// ValidateTrackerTiers validates every URL in every tier and refuses an empty
// tier, which would silently drop an announce slot. The tiers are returned
// unchanged apart from per-URL trimming; use pointer.TrackerTiers to drop
// empty tiers instead of refusing them.
func ValidateTrackerTiers(tiers [][]string) ([][]string, error) {
	for i, tier := range tiers {
		if len(tier) == 0 {
			return nil, fmt.Errorf("tracker tier %d is empty", i+1)
		}
		for j, raw := range tier {
			if _, err := ValidateTrackerURL(raw); err != nil {
				return nil, fmt.Errorf("tracker tier %d, url %d: %w", i+1, j+1, err)
			}
		}
	}
	return tiers, nil
}
