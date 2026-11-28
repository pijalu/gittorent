// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package logx_test

import (
	"testing"

	"github.com/anacrolix/log"

	"github.com/pijalu/gittorent/internal/logx"
)

// TestLevelIsErrorWhenQuiet proves the policy value itself: WARNING is the level the
// torrent client uses for piece bookkeeping on a transfer that succeeded, so the floor has
// to sit at Error. What a user actually sees is asserted end to end, in
// internal/e2e.TestE2ECloneIsQuietOnSuccess, because the libraries bind os.Stderr when the
// logger is built.
func TestLevelIsErrorWhenQuiet(t *testing.T) {
	t.Setenv(logx.EnvDebug, "")
	if logx.Enabled() {
		t.Fatal("library logging is on without GOT_DEBUG")
	}
	if got := logx.Level(); got != log.Error {
		t.Fatalf("quiet level is %v, want %v so warnings are dropped", got, log.Error)
	}
}

// TestDebugSwitchRestoresLibraryLogging proves the escape hatch works: a bug report needs
// what the library thought, and one variable brings it back.
func TestDebugSwitchRestoresLibraryLogging(t *testing.T) {
	for _, value := range []string{"1", "on", "TRUE", "yes", "debug"} {
		t.Setenv(logx.EnvDebug, value)
		if !logx.Enabled() {
			t.Fatalf("GOT_DEBUG=%q did not enable library logging", value)
		}
		if got := logx.Level(); got != log.Debug {
			t.Fatalf("GOT_DEBUG=%q level is %v, want debug detail", value, got)
		}
	}
	for _, value := range []string{"", "0", "off", "no"} {
		t.Setenv(logx.EnvDebug, value)
		if logx.Enabled() {
			t.Fatalf("GOT_DEBUG=%q enabled library logging", value)
		}
	}
}
