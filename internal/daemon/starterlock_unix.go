// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockStarterExclusive takes the single-starter lock without blocking. A
// second starter must wait for the first, not spawn a competing daemon.
func lockStarterExclusive(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

// unlockStarter releases the single-starter lock.
func unlockStarter(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
