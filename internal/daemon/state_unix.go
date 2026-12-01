// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"os"
	"path/filepath"
)

// DefaultStateDir returns the per-user got state directory. The daemon state
// holds runtime records (registry, sockets, logs), so unix-like platforms
// prefer XDG_STATE_HOME; a missing XDG directory falls back under the home
// directory the way systemd defines it.
func DefaultStateDir() string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "got")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "got-daemon-state"
	}
	return filepath.Join(home, ".local", "state", "got")
}
