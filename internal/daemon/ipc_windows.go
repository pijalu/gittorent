// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
)

// pipeName derives the per-user named-pipe endpoint from the state root. The
// per-user suffix keeps separate profiles from sharing a pipe namespace.
func pipeName(stateDir string) string {
	base := strings.ReplaceAll(strings.ToLower(filepath.Base(stateDir)), " ", "-")
	return fmt.Sprintf(`\\.\pipe\got-daemon-%s`, base)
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
