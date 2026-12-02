// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"fmt"
	"net"
	"os"
)

// listenLocal binds the local control socket. It removes a stale socket left
// by a crashed daemon: a leftover file whose connect fails carries no live
// owner, and refusing to bind would leave the daemon permanently unstartable.
// A socket that answers belongs to a live daemon; the caller must reuse or
// stop it instead of stealing the name.
func listenLocal(stateDir string) (net.Listener, func(), error) {
	path := socketPath(stateDir)
	if _, err := os.Stat(path); err == nil {
		if !staleSocket(path) {
			return nil, nil, fmt.Errorf("control socket %s is in use by a live daemon", path)
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { _ = os.Remove(path) }, nil
}

// staleSocket reports whether a socket file at path has no live owner. A
// file that is not a socket at all (for example debris from a crashed
// machine) is stale by definition.
func staleSocket(path string) bool {
	c, err := net.DialTimeout("unix", path, dialTimeout)
	if err != nil {
		return true
	}
	_ = c.Close()
	return false
}
