// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestDialRemotePinsCA proves the client authenticates the remote server by
// an explicitly configured CA (§6: client MUST authenticate the server, and
// no insecure-skip-verify option exists).
func TestDialRemotePinsCA(t *testing.T) {
	addr, caPath, _ := startRemoteDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := DialRemote(ctx, RemoteTarget{
		Addr:     addr,
		CACert:   caPath,
		User:     "client",
		Password: "client-pw",
	})
	if err != nil {
		t.Fatalf("dial remote: %v", err)
	}
	defer func() { _ = c.Close() }()

	h, err := c.Health(ctx)
	if err != nil {
		t.Fatalf("health over remote TLS: %v", err)
	}
	if !h.Ready {
		t.Fatal("remote daemon not ready")
	}
}

// TestDialRemoteRejectsForeignCA: a different CA cannot authenticate the
// server; the connection must fail rather than downgrade.
func TestDialRemoteRejectsForeignCA(t *testing.T) {
	addr, _, _ := startRemoteDaemon(t)
	other := t.TempDir()
	foreign, _ := generateTestCertificate(t, filepath.Join(other, "foreign"), "127.0.0.1")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialRemote(ctx, RemoteTarget{Addr: addr, CACert: foreign, User: "client", Password: "client-pw"})
	if err != nil {
		t.Fatalf("dial with foreign CA: %v", err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Health(ctx); err == nil {
		t.Fatal("foreign CA authenticated the server")
	}
}

// TestDialRemoteWithoutCredentials: dialing is allowed (the endpoint is not
// secret) but the first call is refused generically (§6).
func TestDialRemoteWithoutCredentials(t *testing.T) {
	addr, caPath, _ := startRemoteDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	c, err := DialRemote(ctx, RemoteTarget{Addr: addr, CACert: caPath})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Health(ctx); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous remote health: %v, want Unauthenticated", err)
	}
}

func TestDialRemoteValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := DialRemote(ctx, RemoteTarget{}); !errors.Is(err, ErrRemoteAddrRequired) {
		t.Fatalf("empty target: %v, want ErrRemoteAddrRequired", err)
	}
	dir := t.TempDir()
	if _, err := DialRemote(ctx, RemoteTarget{Addr: "127.0.0.1:1", CACert: filepath.Join(dir, "absent.pem")}); err == nil {
		t.Fatal("missing CA file accepted")
	}
	junk := filepath.Join(dir, "junk.pem")
	if err := os.WriteFile(junk, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DialRemote(ctx, RemoteTarget{Addr: "127.0.0.1:1", CACert: junk}); err == nil {
		t.Fatal("junk CA file accepted")
	}
}
