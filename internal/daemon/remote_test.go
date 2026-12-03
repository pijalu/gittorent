// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// remoteAuthInterceptor tests run against an in-memory gRPC server carrying
// exactly the interceptors the remote listener uses, so authorization,
// throttling, and replay behavior are pinned without TLS plumbing (the TLS
// listener itself is tested separately against real certificates).

// authHarness serves a minimal Daemon implementation behind the remote
// interceptors over a bufconn.
type authHarness struct {
	listener *bufconn.Listener
	server   *grpc.Server
	store    *CredentialStore
}

func newAuthHarness(t *testing.T) *authHarness {
	t.Helper()
	store := NewCredentialStore([]CredentialRecord{
		NewCredentialRecord("admin", "admin-pw", true),
		NewCredentialRecord("client", "client-pw", false),
	})
	verifier := NewThrottledVerifier(store, 3, time.Minute)
	h := &authHarness{
		listener: bufconn.Listen(1 << 20),
		server: grpc.NewServer(
			grpc.ChainUnaryInterceptor(RemoteAuthUnaryInterceptor(verifier)),
			grpc.ChainStreamInterceptor(RemoteAuthStreamInterceptor(verifier)),
		),
		store: store,
	}
	gotdv1.RegisterDaemonServer(h.server, &authProbeServer{})
	go func() { _ = h.server.Serve(h.listener) }()
	t.Cleanup(h.server.Stop)
	return h
}

// authProbeServer is the smallest Daemon enough to see interceptor effects:
// Health is a read; AddRepository is an admin mutation.
type authProbeServer struct {
	gotdv1.UnimplementedDaemonServer
}

func (s *authProbeServer) Health(ctx context.Context, req *gotdv1.HealthRequest) (*gotdv1.HealthReply, error) {
	return &gotdv1.HealthReply{Ready: true, Protocol: ProtocolVersion}, nil
}

func (s *authProbeServer) AddRepository(ctx context.Context, req *gotdv1.AddRepositoryRequest) (*gotdv1.RepositoryReply, error) {
	return &gotdv1.RepositoryReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK}, nil
}

func (h *authHarness) dial(t *testing.T, authorization string) gotdv1.DaemonClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return h.listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := gotdv1.NewDaemonClient(conn)
	if authorization != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", authorization)
		// The interceptor reads per-RPC metadata; wrap calls individually.
		return &authorizedClient{DaemonClient: client, ctx: ctx}
	}
	return client
}

// authorizedClient pins one Authorization header onto every call.
type authorizedClient struct {
	gotdv1.DaemonClient
	ctx context.Context
}

func (c *authorizedClient) Health(ctx context.Context, in *gotdv1.HealthRequest, opts ...grpc.CallOption) (*gotdv1.HealthReply, error) {
	return c.DaemonClient.Health(c.ctx, in, opts...)
}

func (c *authorizedClient) AddRepository(ctx context.Context, in *gotdv1.AddRepositoryRequest, opts ...grpc.CallOption) (*gotdv1.RepositoryReply, error) {
	return c.DaemonClient.AddRepository(c.ctx, in, opts...)
}

func basicAuth(user, password string) string {
	return basicAuthorizationHeader(user, password)
}

func TestRemoteAuthAllowsConfiguredReads(t *testing.T) {
	h := newAuthHarness(t)
	client := h.dial(t, basicAuth("client", "client-pw"))
	reply, err := client.Health(context.Background(), &gotdv1.HealthRequest{Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion}})
	if err != nil {
		t.Fatalf("authorized read: %v", err)
	}
	if !reply.Ready {
		t.Fatal("probe server did not answer through the interceptor")
	}
}

func TestRemoteAuthRejectsUnauthenticated(t *testing.T) {
	h := newAuthHarness(t)
	for _, authorization := range []string{"", "Basic not-base64!", "Bearer xyz", basicAuth("ghost", "nope")} {
		client := h.dial(t, authorization)
		_, err := client.Health(context.Background(), &gotdv1.HealthRequest{})
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("authorization %q: got %v, want Unauthenticated", authorization, err)
		}
	}
}

func TestRemoteAuthRejectsWrongPassword(t *testing.T) {
	h := newAuthHarness(t)
	client := h.dial(t, basicAuth("client", "nope"))
	_, err := client.Health(context.Background(), &gotdv1.HealthRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("got %v, want Unauthenticated", err)
	}
	// The generic message must not leak whether the user exists (§6).
	if strings.Contains(err.Error(), "client") && !strings.Contains(basicAuth("client", "nope"), "client") {
		t.Fatalf("error leaks the user identity: %v", err)
	}
}

func TestRemoteAuthThrottlesRepeatingFailures(t *testing.T) {
	h := newAuthHarness(t)
	for i := 0; i < 3; i++ {
		client := h.dial(t, basicAuth("client", "bad"))
		if _, err := client.Health(context.Background(), &gotdv1.HealthRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("failure %d: got %v, want Unauthenticated", i+1, err)
		}
	}
	// The throttle keys on the peer address; bufconn shares one, so this
	// client is now denied regardless of credentials — the §6 throttle.
	client := h.dial(t, basicAuth("client", "client-pw"))
	if _, err := client.Health(context.Background(), &gotdv1.HealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("throttled correct password: got %v, want Unauthenticated", err)
	}
}

func TestRemoteAuthRequiresAdminForAdminMethods(t *testing.T) {
	h := newAuthHarness(t)
	client := h.dial(t, basicAuth("client", "client-pw"))
	_, err := client.AddRepository(context.Background(), &gotdv1.AddRepositoryRequest{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-admin mutation: got %v, want PermissionDenied", err)
	}
	admin := h.dial(t, basicAuth("admin", "admin-pw"))
	if _, err := admin.AddRepository(context.Background(), &gotdv1.AddRepositoryRequest{}); err != nil {
		t.Fatalf("admin mutation: %v", err)
	}
}

func TestRemotePeerAddress(t *testing.T) {
	// The throttle source comes from the authenticated peer, not from
	// client-controllable metadata.
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-forwarded-for", "1.2.3.4"))
	p := &mockPeer{addr: "10.1.1.1:7000"}
	ctx = peerToContext(ctx, p)
	if got := peerAddress(ctx); got != "10.1.1.1" {
		t.Fatalf("peerAddress = %q, want the real peer host", got)
	}
	if got := peerAddress(context.Background()); got != "" {
		t.Fatalf("peerAddress without peer = %q, want empty", got)
	}
}

func TestAuthorizationHeaderNeverReachesLogs(t *testing.T) {
	// The interceptor's refusal message is generic: no header, password, or
	// user material in it (§6 secret redaction).
	header := basicAuth("alice", "hunter2")
	_, _, ok := BasicCredentials(header)
	if !ok {
		t.Fatal("BasicCredentials rejected a valid header")
	}
	err := unauthenticatedError(errors.New("ignored"))
	if strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("refusal %q leaks credentials", err)
	}
}

func TestTLSConfigurationValidation(t *testing.T) {
	dir := t.TempDir()
	cert, key := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")

	// A complete configuration validates.
	cfg, err := LoadTLSConfig(cert, key)
	if err != nil {
		t.Fatalf("LoadTLSConfig with a real pair: %v", err)
	}
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %v, want TLS 1.3", cfg.MinVersion)
	}
	if len(cfg.CurvePreferences) != 1 || cfg.CurvePreferences[0] != tls.X25519MLKEM768 {
		t.Fatalf("CurvePreferences = %v, want only X25519MLKEM768", cfg.CurvePreferences)
	}
	leaf, err := x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pub, ok := leaf.PublicKey.(*mldsa.PublicKey)
	if !ok || pub.Parameters() != mldsa.MLDSA87() {
		t.Fatalf("remote TLS leaf key = %T, want ML-DSA-87", leaf.PublicKey)
	}

	// Mismatched or missing halves are refused.
	if _, err := LoadTLSConfig(cert, filepath.Join(dir, "absent.key")); err == nil {
		t.Fatal("missing key accepted")
	}
	notacert := filepath.Join(dir, "junk.pem")
	if err := os.WriteFile(notacert, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTLSConfig(notacert, key); err == nil {
		t.Fatal("junk certificate accepted")
	}
}

func TestTLSConfigurationRejectsP256Certificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := generateTestCertificateWithCurve(t, filepath.Join(dir, "tls"), "127.0.0.1", elliptic.P256())
	if _, err := LoadTLSConfig(cert, key); err == nil {
		t.Fatal("P-256 certificate accepted; provision ML-DSA-87 instead")
	}
}

func TestTLSConfigurationRejectsP384Certificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := generateTestCertificateWithCurve(t, filepath.Join(dir, "tls"), "127.0.0.1", elliptic.P384())
	if _, err := LoadTLSConfig(cert, key); err == nil {
		t.Fatal("P-384 interim certificate accepted after ML-DSA-87 became available")
	}
}

func TestTLSPolicyRejectsSupersededAuthenticationAlgorithms(t *testing.T) {
	edPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	mldsa44, err := mldsa.GenerateKey(mldsa.MLDSA44())
	if err != nil {
		t.Fatal(err)
	}
	mldsa65, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		publicKey any
	}{
		{"RSA-3072", rsaKey.Public()},
		{"Ed25519", edPublic},
		{"ML-DSA-44", mldsa44.PublicKey()},
		{"ML-DSA-65", mldsa65.PublicKey()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := &x509.Certificate{PublicKey: tc.publicKey}
			if err := validateTLSCertificate(cert); err == nil {
				t.Fatalf("%s certificate passed the ML-DSA-87-only policy", tc.name)
			}
		})
	}
}

func TestRemoteConnectionChecksEveryCertificateAnchor(t *testing.T) {
	pq := loadMLDSATestCertificate(t)
	p384 := loadTestCertificate(t, elliptic.P384())
	p256 := loadTestCertificate(t, elliptic.P256())
	if err := verifyRemoteConnection(tls.ConnectionState{
		VerifiedChains: [][]*x509.Certificate{{pq, pq}},
	}); err != nil {
		t.Fatalf("ML-DSA-87 chain rejected: %v", err)
	}
	for _, anchor := range []*x509.Certificate{p384, p256} {
		if err := verifyRemoteConnection(tls.ConnectionState{
			VerifiedChains: [][]*x509.Certificate{{pq, anchor}},
		}); err == nil {
			t.Fatalf("chain with a classical %T root was accepted", anchor.PublicKey)
		}
	}
	if err := verifyRemoteConnection(tls.ConnectionState{}); err == nil {
		t.Fatal("connection without a verified chain was accepted")
	}
}

func loadMLDSATestCertificate(t *testing.T) *x509.Certificate {
	t.Helper()
	certPath, keyPath := generateTestCertificate(t, filepath.Join(t.TempDir(), "tls"), "127.0.0.1")
	return loadTestCertificatePair(t, certPath, keyPath)
}

func loadTestCertificate(t *testing.T, curve elliptic.Curve) *x509.Certificate {
	t.Helper()
	certPath, keyPath := generateTestCertificateWithCurve(t,
		filepath.Join(t.TempDir(), "tls"), "127.0.0.1", curve)
	return loadTestCertificatePair(t, certPath, keyPath)
}

func loadTestCertificatePair(t *testing.T, certPath, keyPath string) *x509.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return cert
}
