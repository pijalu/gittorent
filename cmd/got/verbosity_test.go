// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"testing"

	"github.com/pijalu/got/internal/logx"
)

func TestCumulativeVerbosityFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want int
	}{
		{name: "default", args: []string{"version"}, want: 0},
		{name: "short before command", args: []string{"-v", "version"}, want: 1},
		{name: "debug before command", args: []string{"-vv", "version"}, want: 2},
		{name: "trace before command", args: []string{"-vvv", "version"}, want: 3},
		{name: "long repeated", args: []string{"--verbose", "--verbose", "version"}, want: 2},
		{name: "short and long", args: []string{"-v", "--verbose", "--verbose", "version"}, want: 3},
		{name: "command flag", args: []string{"init", "-vv", "--repo", t.TempDir(), "--no-daemon"}, want: 2},
		{name: "daemon command flag", args: []string{"daemon", "-vvv", "status", "--daemon-state-dir", t.TempDir()}, want: 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(logx.EnvDebug, "")
			t.Setenv(logx.EnvVerbose, "")
			logx.ResetVerbosity()
			t.Cleanup(logx.ResetVerbosity)
			_ = run(test.args) // The daemon-status case intentionally has no server.
			if got := logx.Verbosity(); got != test.want {
				t.Fatalf("verbosity after %v = %d, want %d", test.args, got, test.want)
			}
		})
	}
}

func TestVerbosityStopsAtDoubleDash(t *testing.T) {
	logx.ResetVerbosity()
	t.Cleanup(logx.ResetVerbosity)
	if err := run([]string{"add", "--repo", t.TempDir(), "--", "-vvv"}); err == nil {
		t.Fatal("non-repository add unexpectedly succeeded")
	}
	if got := logx.Verbosity(); got != 0 {
		t.Fatalf("positional -vvv changed verbosity to %d", got)
	}
}
