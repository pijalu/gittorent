// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"context"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"google.golang.org/grpc"
)

// dialTarget returns the gRPC target and dial options for the per-user named
// pipe. gRPC has no native named-pipe transport, so the connection is dialed
// through a custom context dialer backed by go-winio. The pipe name is scoped
// to the user's profile; ACL validation of the peer identity is part of the
// security milestone.
func dialTarget(stateDir string) (string, []grpc.DialOption, error) {
	name := pipeName(stateDir)
	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		timeout := dialTimeout
		deadline, ok := ctx.Deadline()
		if ok {
			if d := time.Until(deadline); d < timeout {
				timeout = d
			}
		}
		return winio.DialPipe(name, &timeout)
	}
	target := "passthrough:///" + name
	return target, []grpc.DialOption{grpc.WithContextDialer(dialer)}, nil
}

// localListener binds the control listener for one foreground daemon.
func localListener(stateDir string) (net.Listener, func(), error) {
	l, err := winio.ListenPipe(pipeName(stateDir), nil)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { _ = l.Close() }, nil
}
