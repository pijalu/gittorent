// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"strings"
	"testing"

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
