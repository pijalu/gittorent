// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockStarterExclusive takes the single-starter record lock without
// blocking: LOCKFILE_FAIL_IMMEDIATELY reports a concurrent starter instead
// of waiting for it.
func lockStarterExclusive(f *os.File) error {
	overlapped := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1, // lock one byte
		0,
		overlapped,
	)
}

// unlockStarter releases the single-starter record lock.
func unlockStarter(f *os.File) error {
	overlapped := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, overlapped)
}
