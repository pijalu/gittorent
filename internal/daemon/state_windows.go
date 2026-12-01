// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"os"
	"path/filepath"
)

// DefaultStateDir returns the per-user got state directory under
// LOCALAPPDATA, the Windows location for per-user application state.
func DefaultStateDir() string {
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		return filepath.Join(dir, "got", "state")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "got-daemon-state"
	}
	return filepath.Join(home, "AppData", "Local", "got", "state")
}
