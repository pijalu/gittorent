// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

// Windows stubs for the unix crash-model helpers. The M25.1 tests that need
// them skip on Windows before calling in, but the package must still compile.

import "testing"

// killPID is unreachable on Windows: TestCrashRecoverySoakAfterSigkill skips.
func killPID(t *testing.T, pid int) {
	t.Skipf("SIGKILL is a unix crash model; pid %d not signalled", pid)
}

// waitProcessGone is unreachable on Windows for the same reason.
func waitProcessGone(t *testing.T, pid int) {
	t.Skipf("process-gone polling is the unix crash model; pid %d", pid)
}

// serveUnderFileDescriptorBudget has no unix rlimit to constrain on Windows;
// the caller skips on GOOS=windows before reaching here.
func serveUnderFileDescriptorBudget(t *testing.T, budget uint64) {
	t.Skipf("RLIMIT_NOFILE is a unix resource; budget %d not applied", budget)
}
