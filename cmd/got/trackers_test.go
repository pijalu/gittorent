// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/torrentx"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

func TestTrackerFlagsSelectExplicitSetListAndDisable(t *testing.T) {
	root := t.TempDir()
	listPath := filepath.Join(root, "list.txt")
	if err := os.WriteFile(listPath, []byte("http://one.example/announce\nudp://two.example:6969/announce\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	explicit := trackerFlags{values: []string{"http://a.example/announce,udp://b.example:6969/announce", "https://c.example/announce"}}
	selection, err := explicit.selection(context.Background(), root)
	if err != nil || len(selection.Tiers) != 2 || len(selection.Tiers[0]) != 2 {
		t.Fatalf("explicit selection = %+v, %v", selection, err)
	}
	fromList := trackerFlags{list: listPath}
	selection, err = fromList.selection(context.Background(), root)
	if err != nil || len(selection.Tiers) != 2 || selection.Tiers[1][0] != "udp://two.example:6969/announce" {
		t.Fatalf("list selection = %+v, %v", selection, err)
	}
	disabled := trackerFlags{noTracker: true}
	selection, err = disabled.selection(context.Background(), root)
	if err != nil || !selection.Disabled || len(selection.Tiers) != 0 {
		t.Fatalf("disabled selection = %+v, %v", selection, err)
	}
}

func TestTrackerFlagsRejectConflicts(t *testing.T) {
	root := t.TempDir()
	listPath := filepath.Join(root, "list.txt")
	for _, flags := range []trackerFlags{{noTracker: true, values: []string{"http://a.example/announce"}}, {noTracker: true, list: listPath}, {values: []string{"http://a.example/announce"}, list: listPath}} {
		if _, err := flags.selection(context.Background(), root); err == nil {
			t.Fatalf("conflicting flags %+v were accepted", flags)
		}
	}
}

func TestTrackerFlagsCrossEnvironmentWithoutLosingTiers(t *testing.T) {
	flags := trackerFlags{values: []string{"http://a.example/announce,udp://b.example:6969/announce", "https://c.example/announce"}}
	t.Setenv(trackerlist.EnvNoTracker, "1")
	if err := flags.applyEnv(); err != nil {
		t.Fatalf("applyEnv: %v", err)
	}
	if got := os.Getenv(trackerlist.EnvNoTracker); got != "0" {
		t.Fatalf("GOT_NO_TRACKER = %q, explicit --tracker must override it", got)
	}
	selection, err := trackerlist.Resolve(context.Background(), t.TempDir())
	if err != nil || len(selection.Tiers) != 2 || len(selection.Tiers[0]) != 2 {
		t.Fatalf("environment round trip = %+v, %v", selection, err)
	}
	args := strings.Join(flags.childArgs(), " ")
	if strings.Count(args, "--tracker") != 2 || strings.Contains(args, "--tracker-list") {
		t.Fatalf("childArgs = %q", args)
	}
	if got := os.Getenv(torrentx.EnvTrackers); !strings.Contains(got, "\n") {
		t.Fatalf("GOT_TRACKERS = %q, want newline-separated tiers", got)
	}
}

func TestNoTrackerFlagOverridesCarrierEnvironment(t *testing.T) {
	t.Setenv(torrentx.EnvTrackers, "http://a.example/announce")
	flags := trackerFlags{noTracker: true}
	if err := flags.applyEnv(); err != nil {
		t.Fatal(err)
	}
	selection, err := trackerlist.Resolve(context.Background(), t.TempDir())
	if err != nil || !selection.Disabled || len(selection.Tiers) != 0 {
		t.Fatalf("disabled environment = %+v, %v", selection, err)
	}
	if args := strings.Join(flags.childArgs(), " "); args != "--no-tracker" {
		t.Fatalf("childArgs = %q", args)
	}
}
