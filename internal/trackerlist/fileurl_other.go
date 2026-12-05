// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package trackerlist

func filePathFromURL(path string) string {
	return path
}
