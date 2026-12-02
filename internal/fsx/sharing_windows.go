// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package fsx

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// sharingViolation reports whether err is Windows' "file in use" or
// "delete pending" — the only removal failures a short wait can cure: a
// handle is still open somewhere (antivirus, indexer, or a peer closing in
// the background) and the delete can succeed once it lets go.
func sharingViolation(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == windows.ERROR_SHARING_VIOLATION || errno == windows.ERROR_DELETE_PENDING
}
