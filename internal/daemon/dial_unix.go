// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"fmt"
	"net"
	"os"

	"google.golang.org/grpc"
)

// dialTarget returns the gRPC target and dial options for the local unix
// socket. The socket lives in a user-only directory (0700), which is the
// transport's credential boundary; the serving code additionally checks peer
// credentials where the platform reports them.
func dialTarget(stateDir string) (string, []grpc.DialOption, error) {
	l := NewLayout(stateDir)
	if _, err := os.Stat(l.Socket); err != nil {
		return "", nil, fmt.Errorf("no daemon socket at %s: %w", l.Socket, os.ErrNotExist)
	}
	// grpc.NewClient connects lazily; the unix scheme dials the absolute path.
	return "unix://" + l.Socket, nil, nil
}

// localListener binds the control listener for one foreground daemon.
func localListener(stateDir string) (net.Listener, func(), error) {
	return listenLocal(stateDir)
}
