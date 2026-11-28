// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package fetch

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockFileExclusive blocks until the caller holds an exclusive flock on f.
func lockFileExclusive(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX)
}

// lockFileShared blocks until the caller holds a shared flock on f. Any number
// of shared holders may hold it together; it excludes only exclusive holders.
func lockFileShared(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_SH)
}

// unlockFile releases the flock taken by lockFileExclusive or lockFileShared.
func unlockFile(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
