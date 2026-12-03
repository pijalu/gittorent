// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// Remote control plane security (plan/daemon.md §6): gRPC over TLS with RFC
// 7617 Basic authentication, per-user authorization, per-source throttling,
// and finite limits. The remote listener is an explicit operator opt-in; the
// local socket keeps its OS credential boundary and no interceptors.

const (
	// Remote control requires PQ hybrid key establishment. Leaving
	// CurvePreferences empty would permit classical fallback and would let
	// GODEBUG disable ML-KEM, so both peers name the RFC 10024 group explicitly.
	tlsMinVersion     = tls.VersionTLS13
	tlsMinVersionName = "TLS 1.3"
	// authorizationHeader is the gRPC metadata key carrying the RFC 7617
	// value. Credentials cross the wire only inside the TLS channel.
	authorizationHeader = "authorization"
)

// RemoteAccess is the validated remote listener configuration an operator
// provides: none of it has defaults, because remote access is opt-in.
type RemoteAccess struct {
	ListenAddr  string   // --remote-listen
	TLSCert     string   // --remote-tls-cert
	TLSKey      string   // --remote-tls-key
	BasicFile   string   // --remote-basic-file
	SourceRoots []string // --remote-source-roots (§10): allowed remote add paths
}

// Validate refuses incomplete configurations: plaintext remote TCP or a
// listener without all three artifacts is an operator error, not a fallback
// (§6: enabling remote access requires all of the listed pieces).
func (r RemoteAccess) Validate() error {
	if r.ListenAddr == "" {
		return errors.New("remote access needs --remote-listen ADDR")
	}
	if r.TLSCert == "" || r.TLSKey == "" {
		return errors.New("remote access needs --remote-tls-cert and --remote-tls-key; plaintext remote TCP is not supported")
	}
	if r.BasicFile == "" {
		return errors.New("remote access needs --remote-basic-file with provisioned Basic credentials")
	}
	if _, _, err := net.SplitHostPort(r.ListenAddr); err != nil {
		return fmt.Errorf("invalid --remote-listen %q: %w", r.ListenAddr, err)
	}
	return nil
}

// IsWildcardBind reports whether the listen address would accept traffic from
// every interface, which §6 allows only behind an explicit confirmation.
func (r RemoteAccess) IsWildcardBind() bool {
	host, _, err := net.SplitHostPort(r.ListenAddr)
	if err != nil {
		return false
	}
	return host == "" || host == "0.0.0.0" || host == "::" || host == "[::]"
}

// LoadTLSConfig loads and validates the server certificate pair and applies
// the §6 floor. A bad pair is a startup failure, never a downgrade.
func LoadTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load remote TLS material: %w", err)
	}
	if err := validateTLSCertificates(cert.Certificate); err != nil {
		return nil, fmt.Errorf("load remote TLS material: %w", err)
	}
	cfg := remoteTLSConfig()
	cfg.Certificates = []tls.Certificate{cert}
	// gRPC requires HTTP/2 via ALPN; grpc-go >= 1.67 refuses peers that
	// do not negotiate it, so the terminating listener must offer h2.
	cfg.NextProtos = []string{"h2"}
	return cfg, nil
}

// remoteTLSConfig is the common client/server transport policy. TLS 1.3 plus
// an explicit X25519MLKEM768-only group list prevents silent classical fallback.
func remoteTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:       tlsMinVersion,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
	}
}

// validateTLSCertificates applies the advisory's final authentication algorithm.
// Go 1.27 supports ML-DSA-87 in X.509 and TLS 1.3; every chain key must use it.
// Classical and smaller ML-DSA parameter sets are refused, not fallbacks.
func validateTLSCertificates(chain [][]byte) error {
	if len(chain) == 0 {
		return errors.New("remote TLS certificate chain is empty")
	}
	for _, der := range chain {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return fmt.Errorf("parse remote TLS certificate: %w", err)
		}
		if err := validateTLSCertificate(cert); err != nil {
			return err
		}
	}
	return nil
}

func validateTLSCertificate(cert *x509.Certificate) error {
	if pub, ok := cert.PublicKey.(*mldsa.PublicKey); ok && pub.Parameters() == mldsa.MLDSA87() {
		return nil
	}
	return fmt.Errorf("remote TLS certificate %q uses %T; provision an ML-DSA-87 certificate", cert.Subject.CommonName, cert.PublicKey)
}

// verifyRemoteConnection runs after ordinary X.509 verification and applies
// the same algorithm floor to every anchor in each verified chain. Checking
// only the leaf would leave a vulnerable root able to authenticate the server.
func verifyRemoteConnection(state tls.ConnectionState) error {
	if len(state.VerifiedChains) == 0 {
		return errors.New("remote TLS established no verified certificate chain")
	}
	for _, chain := range state.VerifiedChains {
		for _, cert := range chain {
			if err := validateTLSCertificate(cert); err != nil {
				return err
			}
		}
	}
	return nil
}

// generateTestCertificate writes a self-signed pair for loopback tests into
// prefix.crt / prefix.key. Production material comes from the operator.
func generateTestCertificate(t testingTB, prefix, host string) (certPath, keyPath string) {
	t.Helper()
	key, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatalf("generate ML-DSA-87 test key: %v", err)
	}
	return generateTestCertificateWithSigner(t, prefix, host, key.PublicKey(), key)
}

func generateTestCertificateWithCurve(t testingTB, prefix, host string, curve elliptic.Curve) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	return generateTestCertificateWithSigner(t, prefix, host, &key.PublicKey, key)
}

func generateTestCertificateWithSigner(t testingTB, prefix, host string, publicKey any, privateKey crypto.Signer) (certPath, keyPath string) {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("generate test serial: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, publicKey, privateKey)
	if err != nil {
		t.Fatalf("generate test certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certPath, keyPath = prefix+".crt", prefix+".key"
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// testingTB is the slice of testing.TB the helpers need, so both *testing.T
// and *testing.B can provision loopback material.
type testingTB interface {
	Helper()
	Fatalf(format string, args ...any)
	Fatal(args ...any)
}

// peerAddress extracts the host of the authenticated peer for throttling.
// Client-supplied forwarding headers are ignored by construction: the value
// comes from the transport, which the attacker does not control.
func peerAddress(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p == nil || p.Addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return p.Addr.String()
	}
	return host
}

// mockPeer lets tests inject a peer without a socket.
type mockPeer struct{ addr string }

func (m *mockPeer) String() string { return m.addr }

// peerToContext attaches a peer to an incoming context (tests only).
func peerToContext(ctx context.Context, p *mockPeer) context.Context {
	return peer.NewContext(ctx, &peer.Peer{Addr: mockAddr(p.addr)})
}

type mockAddr string

func (a mockAddr) Network() string { return "mock" }
func (a mockAddr) String() string  { return string(a) }

// unauthenticatedError is the one refusal the remote plane ever returns.
// §6: repeated failures receive generic errors, so the message names nothing
// about the credential, the user, or whether the user exists.
func unauthenticatedError(error) error {
	return status.Error(codes.Unauthenticated, "authentication required: provide valid Basic credentials over TLS")
}

// remoteUser is the authenticated identity the interceptors attach to the
// handler context.
type remoteUser struct {
	name  string
	admin bool
}

type remoteUserKey struct{}

// RemoteAuthUnaryInterceptor authenticates and authorizes one unary RPC
// against the remote credential store (§6). Unauthenticated and throttled
// attempts get the same generic refusal.
func RemoteAuthUnaryInterceptor(verifier *ThrottledVerifier) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		source := peerAddress(ctx)
		user, err := authenticateRemote(ctx, verifier, source)
		if err != nil {
			return nil, err
		}
		if err := authorizeRemote(user, info.FullMethod); err != nil {
			return nil, err
		}
		return handler(context.WithValue(ctx, remoteUserKey{}, user), req)
	}
}

// RemoteAuthStreamInterceptor is the streaming twin of the unary interceptor.
func RemoteAuthStreamInterceptor(verifier *ThrottledVerifier) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		source := peerAddress(ctx)
		user, err := authenticateRemote(ctx, verifier, source)
		if err != nil {
			return err
		}
		if err := authorizeRemote(user, info.FullMethod); err != nil {
			return err
		}
		return handler(srv, &authorizedStream{ServerStream: ss, ctx: context.WithValue(ctx, remoteUserKey{}, user)})
	}
}

// authorizedStream pins the authenticated identity onto the stream context.
type authorizedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authorizedStream) Context() context.Context { return s.ctx }

// authenticateRemote verifies the Basic credential with throttling. Every
// failure path returns the same generic error.
func authenticateRemote(ctx context.Context, verifier *ThrottledVerifier, source string) (remoteUser, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get(authorizationHeader)
	if len(values) == 0 {
		return remoteUser{}, unauthenticatedError(nil)
	}
	user, password, ok := BasicCredentials(values[0])
	if !ok || user == "" || source == "" {
		return remoteUser{}, unauthenticatedError(nil)
	}
	if !verifier.Verify(user, password, source) {
		// Throttled and wrong-password outcomes are indistinguishable (§6).
		return remoteUser{}, unauthenticatedError(nil)
	}
	rec, exists := verifier.store.Lookup(user)
	if !exists || !rec.Enabled {
		return remoteUser{}, unauthenticatedError(nil)
	}
	return remoteUser{name: user, admin: rec.Admin}, nil
}

// authorizeRemote applies the per-user policy: reads are open to every
// authenticated client, state-changing administration needs the admin role
// (§10: remote repo add is administrator-only). The future job RPCs (§7)
// stay client-level operations.
func authorizeRemote(user remoteUser, fullMethod string) error {
	if adminOnlyMethod(fullMethod) && !user.admin {
		return status.Errorf(codes.PermissionDenied, "%s needs an administrator credential", shortMethod(fullMethod))
	}
	return nil
}

// adminOnlyMethods lists the remote methods that change daemon state or
// identity material. Jobs (Pull/Publish/Watch/...) deliberately are not
// here: submitting work is what ordinary clients exist to do.
var adminOnlyMethods = map[string]bool{
	"/gotd.v1.Daemon/AddRepository":    true,
	"/gotd.v1.Daemon/RemoveRepository": true,
	"/gotd.v1.Daemon/Stop":             true,
	"/gotd.v1.Daemon/Prune":            true,
}

func adminOnlyMethod(fullMethod string) bool { return adminOnlyMethods[fullMethod] }

func shortMethod(fullMethod string) string {
	if _, name, found := cutMethod(fullMethod); found {
		return name
	}
	return fullMethod
}

func cutMethod(fullMethod string) (service, method string, found bool) {
	for i := len(fullMethod) - 1; i >= 0; i-- {
		if fullMethod[i] == '/' {
			return fullMethod[:i], fullMethod[i+1:], true
		}
	}
	return fullMethod, "", false
}

// remoteHandshakeTimeout bounds one TLS handshake on an accepted
// connection: slowloris handshakes cost the server nothing but the cap.
const remoteHandshakeTimeout = 10 * time.Second

// remoteMaxConns bounds simultaneous remote connections (§6 finite limits).
const remoteMaxConns = 64

// serveOptions resolves the ServeOption list once.
func serveOptions(opts []ServeOption) serveOpts {
	o := serveOpts{}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// openRemoteListener builds the remote control plane: a TCP listener whose
// accepted connections complete their TLS handshake under a deadline, a
// bounded connection count, and a gRPC server guarded by the Basic auth
// interceptors. The TLS termination happens in the listener, so the gRPC
// server serves HTTP/2 over already-encrypted connections; the security
// properties come from the listener's certificate, not from grpc.Creds.
func openRemoteListener(cfg RemoteAccess, srv *server) (*grpc.Server, net.Listener, string, func(), error) {
	tlsCfg, err := LoadTLSConfig(cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return nil, nil, "", nil, err
	}
	store, err := LoadCredentialStore(cfg.BasicFile)
	if err != nil {
		return nil, nil, "", nil, fmt.Errorf("load remote credentials: %w", err)
	}
	verifier := NewThrottledVerifier(store, 5, throttleWindowValue)
	raw, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, nil, "", nil, fmt.Errorf("bind remote listener: %w", err)
	}
	ln := newTLSListener(raw, tlsCfg)
	replays := newReplayCache(remoteReplayCapacity)
	gs := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxRecvMsgBytes),
		grpc.MaxConcurrentStreams(maxConcurrentStreams),
		grpc.ChainUnaryInterceptor(
			RemoteAuthUnaryInterceptor(verifier),
			remoteReplayUnaryInterceptor(replays),
			remotePathScrubUnaryInterceptor(),
			remoteSourceRootUnaryInterceptor(cfg.SourceRoots),
		),
		grpc.ChainStreamInterceptor(RemoteAuthStreamInterceptor(verifier)),
	)
	gotdv1.RegisterDaemonServer(gs, srv)
	// The publisher endpoint rides the same TLS + Basic-auth security
	// properties as the control plane (§12.1): only the interceptor chain is
	// shared, the service decides writability per repository.
	gotdv1.RegisterPublisherServer(gs, srv)
	return gs, ln, raw.Addr().String(), func() { _ = ln.Close() }, nil
}

// throttleWindowValue is the §6 default lockout for repeated failures.
const throttleWindowValue = time.Minute

// tlsListener is a net.Listener that terminates TLS on every accepted
// connection with a bounded handshake, and refuses connections beyond the
// configured cap. gRPC then serves plain HTTP/2 over the secured channel.
type tlsListener struct {
	net.Listener
	tlsCfg    *tls.Config
	handshake time.Duration
	cap       int

	mu    sync.Mutex
	conns int
}

func newTLSListener(l net.Listener, cfg *tls.Config) *tlsListener {
	return &tlsListener{Listener: l, tlsCfg: cfg, handshake: remoteHandshakeTimeout, cap: remoteMaxConns}
}

func (l *tlsListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if !l.claimConn() {
			// Beyond the cap: refuse immediately rather than queueing an
			// unbounded pile of half-open connections.
			_ = c.Close()
			continue
		}
		tc := tls.Server(c, l.tlsCfg)
		ctx, cancel := context.WithTimeout(context.Background(), l.handshake)
		herr := tc.HandshakeContext(ctx)
		cancel()
		if herr != nil {
			_ = tc.Close()
			l.releaseConn()
			continue
		}
		return &countedConn{Conn: tc, release: l.releaseConn}, nil
	}
}

func (l *tlsListener) claimConn() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conns >= l.cap {
		return false
	}
	l.conns++
	return true
}

func (l *tlsListener) releaseConn() {
	l.mu.Lock()
	l.conns--
	l.mu.Unlock()
}

// countedConn returns its slot when the connection closes.
type countedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *countedConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

// remoteMetadataContext attaches an RFC 7617 Authorization header to an
// outgoing context; tests use it to drive the interceptors.
func remoteMetadataContext(ctx context.Context, authorization string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, authorizationHeader, authorization)
}
