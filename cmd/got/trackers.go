// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/torrentx"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

// trackerFlags carries tracker configuration shared by publishing, serving,
// fetching, and daemon commands. Explicit flags form one coherent choice:
// --tracker replaces the default with URLs, --tracker-list replaces it with a
// file/URL, and --no-tracker disables every tracker carrier.
type trackerFlags struct {
	values    []string
	list      string
	noTracker bool
}

func (f *trackerFlags) register(fs *flag.FlagSet) {
	fs.Var(f, "tracker", "announce URL to use instead of the default list; repeatable, commas form one tier (default $GOT_TRACKERS)")
	fs.StringVar(&f.list, "tracker-list", "", "tracker list file or HTTP(S) URL to use instead of the default (default $GOT_TRACKER_LIST)")
	fs.BoolVar(&f.noTracker, "no-tracker", false, "do not announce to any tracker, including locator and metainfo carriers")
}

func (f *trackerFlags) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(f.values, ",")
}

// Set records one more --tracker occurrence. Validation happens at resolve
// time, before any repository staging or network transfer starts.
func (f *trackerFlags) Set(value string) error {
	f.values = append(f.values, value)
	return nil
}

func (f *trackerFlags) given() bool { return f != nil && len(f.values) > 0 }

func (f *trackerFlags) explicit() bool {
	return f != nil && (f.given() || strings.TrimSpace(f.list) != "" || f.noTracker)
}

func (f *trackerFlags) validate() error {
	if f.noTracker && (f.given() || strings.TrimSpace(f.list) != "") {
		return errors.New("--no-tracker cannot be combined with --tracker or --tracker-list")
	}
	if f.given() && strings.TrimSpace(f.list) != "" {
		return errors.New("--tracker and --tracker-list are alternatives; use one or the other")
	}
	return nil
}

func (f *trackerFlags) selection(ctx context.Context, cacheRoot string) (trackerlist.Selection, error) {
	if err := f.validate(); err != nil {
		return trackerlist.Selection{}, err
	}
	if f.noTracker {
		return trackerlist.Selection{Source: "disabled", Disabled: true}, nil
	}
	if f.given() {
		tiers, err := torrentx.ParseTrackerFlags(f.values)
		return trackerlist.Selection{Tiers: tiers, Source: "flag"}, err
	}
	if strings.TrimSpace(f.list) != "" {
		tiers, err := trackerlist.Load(ctx, f.list, nil)
		return trackerlist.Selection{Tiers: tiers, Source: f.list}, err
	}
	return trackerlist.Resolve(ctx, cacheRoot)
}

// announceTiers resolves configuration even under --no-announce so malformed
// explicit input still fails early; the returned mount-time set is then empty.
func (f *trackerFlags) announceTiers(ctx context.Context, cacheRoot string, announcing bool) ([][]string, bool, error) {
	selection, err := f.selection(ctx, cacheRoot)
	if err != nil {
		return nil, false, err
	}
	if selection.Warning != nil {
		warnf("%v; using %s", selection.Warning, selection.Source)
	}
	if !announcing || selection.Disabled {
		return nil, selection.Disabled, nil
	}
	return selection.Tiers, false, nil
}

// applyEnv makes explicit consumer flags visible to the fetch path and to
// git-remote-got. It also lets publish's automatic daemon handoff inherit the
// same choice instead of silently returning to the public default.
func (f *trackerFlags) applyEnv() error {
	if err := f.validate(); err != nil {
		return err
	}
	if !f.explicit() {
		return nil
	}
	if f.noTracker {
		return os.Setenv(trackerlist.EnvNoTracker, "1")
	}
	if err := os.Setenv(trackerlist.EnvNoTracker, "0"); err != nil {
		return err
	}
	if f.given() {
		if err := os.Setenv(trackerlist.EnvList, ""); err != nil {
			return err
		}
		return os.Setenv(torrentx.EnvTrackers, strings.Join(f.values, "\n"))
	}
	if err := os.Setenv(torrentx.EnvTrackers, ""); err != nil {
		return err
	}
	return os.Setenv(trackerlist.EnvList, f.list)
}

func (f *trackerFlags) childArgs() []string {
	if f.noTracker {
		return []string{"--no-tracker"}
	}
	var args []string
	for _, raw := range f.values {
		args = append(args, "--tracker", raw)
	}
	if strings.TrimSpace(f.list) != "" {
		args = append(args, "--tracker-list", f.list)
	}
	return args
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
