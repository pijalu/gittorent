// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"crypto/sha256"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
)

// pipeName derives the per-user named-pipe endpoint from the state root. The
// name is stable for one state directory (clients recompute it from the same
// path) and unique across directories: the Windows pipe namespace is global
// per user, so two state directories that merely share a base name — test
// temp dirs, two checkouts of one project — must not fight over one pipe.
func pipeName(stateDir string) string {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		abs = stateDir
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(abs))))
	return fmt.Sprintf(`\\.\pipe\got-daemon-%x`, sum[:6])
}

func socketPath(stateDir string) string { return pipeName(stateDir) }

// listenLocal binds the per-user named pipe. Windows named pipes have no
// stale-file cleanup problem: the name exists only while a server listens.
func listenLocal(stateDir string) (net.Listener, func(), error) {
	l, err := winio.ListenPipe(pipeName(stateDir), nil)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { _ = l.Close() }, nil
}

// staleSocket is always nil on Windows: a pipe name never outlives its
// server, so there is nothing stale to detect.
func staleSocket(path string) error { return nil }

// dialLocal connects to the per-user named pipe.
func dialLocal(stateDir string) (net.Conn, error) {
	return winio.DialPipe(pipeName(stateDir), nil)
}
