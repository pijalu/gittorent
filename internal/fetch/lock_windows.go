// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package fetch

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFileExclusive blocks until the caller holds an exclusive LockFileEx record
// lock covering the first byte of f. Windows locks are byte ranges, so one byte
// is the smallest exclusive claim; the file has no content and is never read.
func lockFileExclusive(f *os.File) error {
	overlapped := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK, // no LOCKFILE_FAIL_IMMEDIATELY: block.
		0,
		1, // lock one byte
		0,
		overlapped,
	)
}

// unlockFile releases the record lock taken by lockFileExclusive.
func unlockFile(f *os.File) error {
	overlapped := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, overlapped)
}
