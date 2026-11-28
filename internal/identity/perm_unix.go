// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package identity

import (
	"fmt"
	"os"
)

// checkKeyPermissions refuses a key file that any group or other user can read.
// A repository key is the repository's identity, so a permission slip has to be
// caught at load time rather than trusted.
//
// This gate is unix-only by design: see perm_windows.go for why Windows cannot
// express it through os.FileMode.
func checkKeyPermissions(path string, info os.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("repository key %s has permissions %#o; require 0600", path, perm)
	}
	return nil
}
