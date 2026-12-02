// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// serveForTest runs one foreground daemon against a fresh state root and
// returns the root plus a handle that shuts it down.
func serveForTest(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("daemon did not drain after context cancel")
		}
	})
	// Wait for the control endpoint to answer; if Serve exited early,
	// surface its error instead of a generic timeout.
	select {
	case err := <-done:
		t.Fatalf("daemon Serve exited during startup: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	waitHealthy(t, root)
	return root
}

// waitHealthy polls the local endpoint until Health answers ready.
func waitHealthy(t *testing.T, root string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		c, err := DialLocal(context.Background(), root)
		if err == nil {
			h, herr := c.Health(context.Background())
			_ = c.Close()
			if herr == nil && h.Ready {
				return
			}
			if herr != nil {
				last = herr.Error()
			}
		} else {
			last = err.Error()
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("daemon never became healthy: %s", last)
}

func TestServeHealthReady(t *testing.T) {
	root := serveForTest(t)
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	defer c.Close()
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if h.Protocol != ProtocolVersion {
		t.Fatalf("protocol = %d, want %d", h.Protocol, ProtocolVersion)
	}
	if !h.Ready {
		t.Fatal("ready = false, want true after state recovery")
	}
	if h.Pid != int32(os.Getpid()) {
		t.Fatalf("pid = %d, want %d (in-process server)", h.Pid, os.Getpid())
	}
	if h.Version == "" {
		t.Fatal("version empty; want the got build version")
	}
	pid, err := ReadPID(root)
	if err != nil || pid != os.Getpid() {
		t.Fatalf("PID file = %d, %v; want %d", pid, err, os.Getpid())
	}
}

func TestServeStopDrains(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	waitHealthy(t, root)

	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	if _, err := c.Stop(context.Background(), 5); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	_ = c.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after Stop")
	}
	if _, err := ReadPID(root); !errors.Is(err, ErrNoState) {
		t.Fatalf("PID file after stop: %v, want ErrNoState", err)
	}
	// The endpoint must be gone: a fresh daemon can bind immediately. Dial is
	// lazy — a target that answers nothing still "dials" — so the probe is a
	// Health call, polled briefly because Windows can keep a pipe name
	// observable for a moment after the listener closes.
	deadline := time.Now().Add(5 * time.Second)
	for {
		probe, err := DialLocal(context.Background(), root)
		if err == nil {
			_, err = probe.Health(context.Background())
			_ = probe.Close()
		}
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("health after stop kept succeeding; want refused")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestServeVersionGateRefusesMutation(t *testing.T) {
	root := serveForTest(t)
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	defer c.Close()
	_, err = c.StopWithHeader(context.Background(), &gotdv1.RequestHeader{Protocol: 99}, 5)
	code := status.Code(err)
	if code != codes.FailedPrecondition {
		t.Fatalf("Stop with protocol 99: code = %v, want FailedPrecondition", code)
	}
	// The daemon must still be alive after refusing the mutation.
	h, err := c.Health(context.Background())
	if err != nil || !h.Ready {
		t.Fatalf("Health after refused Stop: %v, %v", h, err)
	}
}

func TestServeHealthAcceptsUnknownFields(t *testing.T) {
	// Protobuf compatibility: a newer client may append optional fields the
	// daemon does not know. The daemon must tolerate them, not reject them.
	root := serveForTest(t)
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	defer c.Close()
	req := &gotdv1.HealthRequest{Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: "x"}}
	wire, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	// Append an unknown field: tag 99 (wire type 2, length-delimited, empty).
	wire = append(wire, 0xCA, 0x06, 0x00)
	var tolerated gotdv1.HealthRequest
	if err := proto.Unmarshal(wire, &tolerated); err != nil {
		t.Fatalf("Unmarshal with unknown field: %v", err)
	}
	h, err := c.HealthWithHeader(context.Background(), tolerated.Header)
	if err != nil {
		t.Fatalf("Health with unknown field: %v", err)
	}
	if !h.Ready {
		t.Fatal("ready = false with unknown field present")
	}
}

func TestServeSurvivesMalformedStream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("raw unix-socket poking is unix-only")
	}
	root := serveForTest(t)
	l := NewLayout(root)
	conn, err := net.DialTimeout("unix", l.Socket, dialTimeout)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// HTTP/2 garbage: the server must close the stream, not the process.
	_, _ = conn.Write([]byte("GARBAGE\r\n\r\n"))
	_ = conn.Close()
	waitHealthy(t, root)
}

func TestServeRejectsOversizedMessage(t *testing.T) {
	root := serveForTest(t)
	c, err := DialLocal(context.Background(), root)
	if err != nil {
		t.Fatalf("DialLocal: %v", err)
	}
	defer c.Close()
	big := strings.Repeat("x", 4<<20) // 4 MiB, over the 1 MiB control bound
	_, err = c.StopWithHeader(context.Background(), &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: big}, 5)
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("oversized request: code = %v, want ResourceExhausted", status.Code(err))
	}
	// And the daemon lives on.
	waitHealthy(t, root)
}

func TestServeRefusesSecondListener(t *testing.T) {
	root := serveForTest(t)
	err := Serve(context.Background(), root)
	if err == nil {
		t.Fatal("second Serve succeeded; want bind conflict")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "use") &&
		!strings.Contains(strings.ToLower(err.Error()), "address") &&
		!strings.Contains(strings.ToLower(err.Error()), "pipe") &&
		!strings.Contains(strings.ToLower(err.Error()), "busy") {
		t.Fatalf("error %v does not name the endpoint conflict", err)
	}
	waitHealthy(t, root) // the first daemon is untouched
}

func TestServeRecoversStaleSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("named pipes leave no stale file behind")
	}
	root := t.TempDir()
	l := NewLayout(root)
	if err := os.MkdirAll(filepath.Dir(l.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	// Debris nobody answers: a crashed daemon's socket file, here simulated
	// by a plain file at the endpoint path (a close unlinks a real socket, so
	// the fixture writes the leftover bytes a crash would leave behind).
	if err := os.WriteFile(l.Socket, []byte("debris"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Socket); err != nil {
		t.Fatalf("stale socket not present: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitHealthy(t, root)
}
