// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/dhtx"

	"github.com/pijalu/gittorent/internal/version"
)

// TestRunVersionPrintsVersion checks that `got version` prints the version
// reported by internal/version and never an empty string.
func TestRunVersionPrintsVersion(t *testing.T) {
	var out bytes.Buffer
	if err := runVersion(&out); err != nil {
		t.Fatalf("runVersion: %v", err)
	}
	want := "got " + version.String() + "\n"
	if out.String() != want {
		t.Fatalf("runVersion printed %q, want %q", out.String(), want)
	}
	if strings.TrimSpace(out.String()) == "got" {
		t.Fatalf("runVersion printed no version: %q", out.String())
	}
}

// TestRunDispatchesVersion ensures the subcommand is reachable from run and
// exits without error.
func TestRunDispatchesVersion(t *testing.T) {
	if err := run([]string{"version"}); err != nil {
		t.Fatalf("run version: %v", err)
	}
}

// TestFlagsBeforeArgsKeepsTrailingFlags is the regression test for the CLI
// defect that made `got clone <repoID> DIR --peer ADDR` silently ignore --peer:
// the flag package stops at the first positional, so flags have to be moved ahead
// of it, values included and booleans not.
func TestFlagsBeforeArgsKeepsTrailingFlags(t *testing.T) {
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	peer := fs.String("peer", "", "peer hints")
	bootstrap := fs.String("bootstrap", "", "dht bootstrap")
	offline := fs.Bool("offline", false, "offline")
	announce := fs.Bool("announce", true, "announce")
	args := flagsBeforeArgs(fs, []string{"got1abc", "DIR", "--peer", "127.0.0.1:6881",
		"--offline", "--bootstrap=127.0.0.1:1", "--announce=false"})
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	if *peer != "127.0.0.1:6881" {
		t.Fatalf("--peer after the directory parsed as %q, want 127.0.0.1:6881", *peer)
	}
	if !*offline {
		t.Fatal("boolean flag after the directory was dropped")
	}
	if *bootstrap != "127.0.0.1:1" {
		t.Fatalf("--bootstrap= parsed as %q", *bootstrap)
	}
	if *announce {
		t.Fatal("--announce=false after the directory was dropped")
	}
	rest := fs.Args()
	if len(rest) != 2 || rest[0] != "got1abc" || rest[1] != "DIR" {
		t.Fatalf("positional arguments reordered: %v", rest)
	}
}

// TestFlagsBeforeArgsLeavesValuesAlone proves a positional that looks like a flag
// value is not stolen by the reordering.
func TestFlagsBeforeArgsLeavesValuesAlone(t *testing.T) {
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	fs.String("peer", "", "peer hints")
	args := flagsBeforeArgs(fs, []string{"DIR", "--peer", "127.0.0.1:6881"})
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	if rest := fs.Args(); len(rest) != 1 || rest[0] != "DIR" {
		t.Fatalf("positional arguments = %v, want just DIR", rest)
	}
}

// TestAnnounceTargetHonoursTheOffSwitch keeps §9.3's "not announcing is legal"
// honest at the command level: --no-announce and --offline must really refuse to
// advertise, while the node keeps serving.
func TestAnnounceTargetHonoursTheOffSwitch(t *testing.T) {
	if target := announceTarget(nil, true); target != nil {
		t.Fatal("a nil node produced an announcer")
	}
	node := &dhtx.Node{}
	if target := announceTarget(node, false); target != nil {
		t.Fatal("--no-announce still produced an announcer")
	}
	if target := announceTarget(node, true); target == nil {
		t.Fatal("announcing was requested but no announcer was produced")
	}
}
