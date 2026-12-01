// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// incompatibleDaemon is a live control endpoint that answers health with a
// protocol this build does not speak: exactly what a daemon left running by
// an older or newer got binary looks like (plan/daemon.md §10).
type incompatibleDaemon struct {
	listener net.Listener
	server   *grpc.Server
}

// startIncompatibleDaemon binds the state root's real control socket and
// serves a health reply from a different protocol generation.
func startIncompatibleDaemon(t *testing.T, stateDir string) *incompatibleDaemon {
	t.Helper()
	l := NewLayout(stateDir)
	if err := os.MkdirAll(filepath.Dir(l.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	li, err := net.Listen("unix", l.Socket)
	if err != nil {
		t.Fatalf("bind control socket: %v", err)
	}
	srv := grpc.NewServer()
	gotdv1.RegisterDaemonServer(srv, &alienServer{})
	go func() { _ = srv.Serve(li) }()
	t.Cleanup(srv.Stop)
	return &incompatibleDaemon{listener: li, server: srv}
}

// alienServer speaks one protocol past what this build negotiates, and
// reports ready so the mismatch — not a startup race — is what fails.
type alienServer struct {
	gotdv1.UnimplementedDaemonServer
}

func (a *alienServer) Health(ctx context.Context, req *gotdv1.HealthRequest) (*gotdv1.HealthReply, error) {
	return &gotdv1.HealthReply{
		Protocol: ProtocolVersion + 1,
		Version:  "alien",
		Pid:      int32(os.Getpid()),
		Ready:    true,
	}, nil
}

// TestEnsureLocalRejectsIncompatibleProtocol pins the §10 contract: a running
// daemon with an incompatible major protocol is not reused, no second daemon
// is spawned against it, and the error tells the operator what to do — an
// upgrade/restart instruction, never a silent switch.
func TestEnsureLocalRejectsIncompatibleProtocol(t *testing.T) {
	root := t.TempDir()
	alien := startIncompatibleDaemon(t, root)

	_, err := EnsureLocal(root, 5*time.Second)
	if err == nil {
		t.Fatal("EnsureLocal reused an incompatible daemon")
	}
	if !strings.Contains(err.Error(), "protocol") {
		t.Fatalf("error %v, want the protocol mismatch named", err)
	}
	if !strings.Contains(err.Error(), "got daemon stop") {
		t.Fatalf("error %v, want the restart instruction", err)
	}
	// The alien daemon still owns the socket: nothing stole or restarted it.
	if _, err := os.Stat(alien.listener.Addr().String()); err != nil {
		t.Fatalf("alien socket disturbed: %v", err)
	}
}
