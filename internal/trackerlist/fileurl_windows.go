// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package trackerlist

import "path/filepath"

func filePathFromURL(path string) string {
	path = filepath.FromSlash(path)
	// Canonical Windows file URLs spell a drive path as /C:/... . Windows
	// filesystem calls need the URL-only leading separator removed.
	if len(path) >= 3 && path[0] == '\\' && path[2] == ':' {
		return path[1:]
	}
	return path
}
