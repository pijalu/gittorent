// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package identity

import "os"

// checkKeyPermissions is a no-op on Windows.
//
// There is no 0600 mode to enforce: os.Stat reports 0666 for any writable file
// and 0444 for a read-only one, so the unix "group/other readable" test would
// reject every Windows key file, including the correct ones. Confidentiality of
// the key is an NTFS ACL property, which os.FileMode does not carry; the key is
// created inside the repository state directory like every other got file.
func checkKeyPermissions(string, os.FileInfo) error {
	return nil
}
