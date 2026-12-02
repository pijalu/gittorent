// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"strings"

	"github.com/pijalu/gittorent/internal/torrentx"
)

// trackerFlags carries the repeated --tracker values a serving or publishing
// command accepts. Each flag occurrence is one announce tier (BEP 12); commas
// split URLs within a tier. Unset, the environment's GOT_TRACKERS applies —
// flag over environment, the same precedence every other got flag follows.
type trackerFlags struct {
	values []string
}

func (f *trackerFlags) register(fs *flag.FlagSet) {
	fs.Var(f, "tracker", "announce URL to publish/announce to; repeatable, commas form one tier (default $GOT_TRACKERS)")
}

func (f *trackerFlags) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(f.values, ",")
}

// Set records one more --tracker occurrence. Flag.Value requires it; the
// comma/tier grammar and URL validation happen at resolve time so `--help`
// never needs a network-free parse error path.
func (f *trackerFlags) Set(value string) error {
	f.values = append(f.values, value)
	return nil
}

// given reports whether any --tracker flag was passed at all.
func (f *trackerFlags) given() bool { return f != nil && len(f.values) > 0 }

// tiers resolves the flag-over-environment precedence into validated announce
// tiers. An explicit flag replaces the environment entirely (first hit wins,
// plan/tracker.md §3); both forms accept the same grammar.
func (f *trackerFlags) tiers() ([][]string, error) {
	if f.given() {
		return torrentx.ParseTrackerFlags(f.values)
	}
	return torrentx.TrackerTiersFromEnv()
}

// flatTrackers is the resolved tiers as one flat URL list, the shape magnet
// output lines carry.
func (f *trackerFlags) flatTrackers() ([]string, error) {
	tiers, err := f.tiers()
	if err != nil {
		return nil, err
	}
	return flattenTrackerTiers(tiers), nil
}

// flattenTrackerTiers renders a tier set as one flat URL list in tier order,
// deduplicated: the shape status output and magnet links carry.
func flattenTrackerTiers(tiers [][]string) []string {
	out := make([]string, 0, len(tiers))
	seen := make(map[string]bool)
	for _, tier := range tiers {
		for _, url := range tier {
			if !seen[url] {
				seen[url] = true
				out = append(out, url)
			}
		}
	}
	return out
}

// announceTiers is tiers() under the --no-announce switch: with announcing
// suppressed the process adds no tracker URLs of its own (the metainfo still
// carries what the publisher wrote; --no-announce governs announcing, not
// what a publication names).
func (f *trackerFlags) announceTiers(announcing bool) ([][]string, error) {
	tiers, err := f.tiers()
	if err != nil {
		return nil, err
	}
	if !announcing {
		return nil, nil
	}
	return tiers, nil
}
