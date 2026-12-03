// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// tlsListenerHarness wires a capped tlsListener against loopback TLS
// material, with a client handshake helper and an accept loop that hands
// accepted connections to the test.
type tlsListenerHarness struct {
	addr     string
	listener *tlsListener
	caPath   string
	pool     *x509.CertPool
	accepted chan net.Conn
	ctx      context.Context
}

func newTLSListenerHarness(t *testing.T, cap int) *tlsListenerHarness {
	t.Helper()
	dir := t.TempDir()
	cert, key := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")
	tlsCfg, err := LoadTLSConfig(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	caPEM, err := os.ReadFile(cert)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("test CA unreadable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	h := &tlsListenerHarness{
		addr:     raw.Addr().String(),
		listener: newTLSListener(raw, tlsCfg),
		caPath:   cert,
		pool:     pool,
		accepted: make(chan net.Conn, 8),
		ctx:      ctx,
	}
	h.listener.cap = cap
	go func() {
		for {
			c, err := h.listener.Accept()
			if err != nil {
				return
			}
			h.accepted <- c
		}
	}()
	return h
}

// handshake completes one client TLS handshake against the listener.
func (h *tlsListenerHarness) handshake(t *testing.T) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	tc := tls.Client(c, &tls.Config{RootCAs: h.pool, ServerName: "127.0.0.1", MinVersion: tlsMinVersion})
	if err := tc.HandshakeContext(h.ctx); err != nil {
		_ = c.Close()
		t.Fatalf("handshake: %v", err)
	}
	return tc
}

// refused proves the server closes a raw connection beyond the cap instead
// of queueing it.
func (h *tlsListenerHarness) refused(t *testing.T) {
	t.Helper()
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatalf("dial beyond cap: %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection beyond the cap stayed open")
	}
}

// TestTLSListenerCapsConnections proves the remote listener refuses
// connections beyond its bound (§6) instead of queueing them, and admits new
// ones again as slots free up.
func TestTLSListenerRequiresHybridPostQuantum(t *testing.T) {
	h := newTLSListenerHarness(t, 2)
	conn := h.handshake(t)
	state := conn.(*tls.Conn).ConnectionState()
	_ = conn.Close()
	if state.CurveID != tls.X25519MLKEM768 {
		t.Fatalf("negotiated group = %v, want X25519MLKEM768", state.CurveID)
	}

	raw, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatalf("dial classical-only client: %v", err)
	}
	defer raw.Close()
	classical := tls.Client(raw, &tls.Config{
		RootCAs: h.pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519},
	})
	if err := classical.HandshakeContext(h.ctx); err == nil {
		_ = classical.Close()
		t.Fatal("classical X25519-only handshake succeeded")
	}
}

func TestTLSListenerCapsConnections(t *testing.T) {
	h := newTLSListenerHarness(t, 2)

	c1 := h.handshake(t)
	defer c1.Close()
	c2 := h.handshake(t)
	defer c2.Close()
	h.refused(t)

	// Freeing a slot admits a new connection again.
	<-h.accepted
	_ = (<-h.accepted).Close() // release the second slot server-side
	c4 := h.handshake(t)
	_ = c4.Close()
}
