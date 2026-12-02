// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package fsx

// sharingViolation is always false off Windows: unix unlink never fails
// because another process has the file open.
func sharingViolation(err error) bool {
	_ = err
	return false
}
