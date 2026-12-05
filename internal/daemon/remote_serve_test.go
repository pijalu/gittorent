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
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
)

// startRemoteDaemon runs a real remote listener in this process against the
// real daemon server implementation, with loopback TLS material and a
// provisioned credential file.
func startRemoteDaemon(t *testing.T, extraServeOpts ...ServeOption) (addr string, caPath string, creds string) {
	t.Helper()
	return startRemoteDaemonRemote(t, nil, extraServeOpts...)
}

// startRemoteDaemonRemote is the harness with a RemoteAccess mutator, for
// tests that need source roots or other remote-plane configuration.
func startRemoteDaemonRemote(t *testing.T, mutate func(*RemoteAccess), extraServeOpts ...ServeOption) (addr string, caPath string, creds string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "state")
	cert, key := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")
	basic := filepath.Join(dir, "basic.json")
	if err := WriteCredentialFile(basic, []CredentialRecord{
		NewCredentialRecord("admin", "admin-pw", true),
		NewCredentialRecord("client", "client-pw", false),
	}); err != nil {
		t.Fatal(err)
	}
	remote := RemoteAccess{ListenAddr: "127.0.0.1:0", TLSCert: cert, TLSKey: key, BasicFile: basic}
	if mutate != nil {
		mutate(&remote)
	}
	opts := append([]ServeOption{
		WithRemote(remote),
		WithCacheRoot(filepath.Join(dir, "cache")),
	}, extraServeOpts...)

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(context.Background(), root, opts...) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := DialLocal(ctx, root)
		if err == nil {
			_, _ = c.Stop(ctx, 2)
			_ = c.Close()
		}
		// The drain flushes counters.json and removes the PID file last; wait
		// for that marker so TempDir cleanup cannot race the exiting daemon.
		waitForDaemonExit(t, root)
	})
	// Wait for the remote endpoint to be reported.
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := tryStatus(root)
		if err == nil && st.Listen != "" && st.Listen != "local" {
			return st.Listen, cert, basicAuth("client", "client-pw")
		}
		select {
		case err := <-serveErr:
			t.Fatalf("remote daemon exited: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("remote listener never came up")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitForDaemonExit waits until the daemon's PID file is gone — the drain's
// last write — so a test's TempDir cleanup cannot race the exiting daemon.
func waitForDaemonExit(t *testing.T, root string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := ReadPID(root); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("remote daemon did not drain within 10s")
}

// dialRemoteTLS connects a real TLS client: pinned CA, RFC 7617 header.
func dialRemoteTLS(t *testing.T, addr, caPath, authorization string) gotdv1.DaemonClient {
	t.Helper()
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("test CA unreadable")
	}
	tlsCreds := credentials.NewTLS(&tls.Config{RootCAs: pool, MinVersion: tlsMinVersion})
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(tlsCreds))
	if err != nil {
		t.Fatalf("dial remote: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := gotdv1.NewDaemonClient(conn)
	if authorization == "" {
		return client
	}
	// Remote header injection is per-call via the context in the wrapper.
	return &remoteHeaderClient{DaemonClient: client, authorization: authorization}
}

type remoteHeaderClient struct {
	gotdv1.DaemonClient
	authorization string
}

func (c *remoteHeaderClient) ctx(ctx context.Context) context.Context {
	return remoteMetadataContext(ctx, c.authorization)
}

func (c *remoteHeaderClient) Health(ctx context.Context, in *gotdv1.HealthRequest, opts ...grpc.CallOption) (*gotdv1.HealthReply, error) {
	return c.DaemonClient.Health(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) Status(ctx context.Context, in *gotdv1.StatusRequest, opts ...grpc.CallOption) (*gotdv1.StatusReply, error) {
	return c.DaemonClient.Status(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) AddRepository(ctx context.Context, in *gotdv1.AddRepositoryRequest, opts ...grpc.CallOption) (*gotdv1.RepositoryReply, error) {
	return c.DaemonClient.AddRepository(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) ListRepositories(ctx context.Context, in *gotdv1.ListRepositoriesRequest, opts ...grpc.CallOption) (*gotdv1.ListRepositoriesReply, error) {
	return c.DaemonClient.ListRepositories(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) Prune(ctx context.Context, in *gotdv1.PruneRequest, opts ...grpc.CallOption) (*gotdv1.PruneReply, error) {
	return c.DaemonClient.Prune(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) PruneRoot(ctx context.Context, in *gotdv1.PruneRequest, opts ...grpc.CallOption) (*gotdv1.PruneReply, error) {
	return c.DaemonClient.PruneRoot(c.ctx(ctx), in, opts...)
}

func (c *remoteHeaderClient) Publish(ctx context.Context, in *gotdv1.PublishRequest, opts ...grpc.CallOption) (*gotdv1.JobReply, error) {
	return c.DaemonClient.Publish(c.ctx(ctx), in, opts...)
}

func TestDialRemoteRequiresHybridPostQuantum(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")
	certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	gotdv1.RegisterDaemonServer(server, &authProbeServer{})
	listener := tls.NewListener(raw, &tls.Config{
		Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519}, NextProtos: []string{"h2"},
	})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })

	client, err := DialRemote(context.Background(), RemoteTarget{Addr: raw.Addr().String(), CACert: certPath})
	if err != nil {
		t.Fatalf("DialRemote: %v", err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Health(ctx); err == nil {
		t.Fatal("remote client accepted a classical X25519-only server")
	}
}

func TestRemoteServeAnswersTLSWithBasicAuth(t *testing.T) {
	addr, caPath, creds := startRemoteDaemon(t)
	client := dialRemoteTLS(t, addr, caPath, creds)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := client.Health(ctx, &gotdv1.HealthRequest{Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion}})
	if err != nil {
		t.Fatalf("health over remote TLS: %v", err)
	}
	if !reply.Ready {
		t.Fatal("remote daemon not ready")
	}
}

func TestRemoteServeRejectsPlaintextAttempt(t *testing.T) {
	addr, _, _ := startRemoteDaemon(t)
	// A client that refuses TLS cannot even complete a handshake: the server
	// speaks TLS on every accepted connection (§6 plaintext prohibition).
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	client := gotdv1.NewDaemonClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = client.Health(ctx, &gotdv1.HealthRequest{})
	if err == nil {
		t.Fatal("plaintext client succeeded against a TLS-only listener")
	}
}

func TestRemoteServeBadCertificateMaterialFailsStartup(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "state")
	junk := filepath.Join(dir, "junk.pem")
	if err := os.WriteFile(junk, []byte("no certificates here"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Serve(context.Background(), root,
		WithRemote(RemoteAccess{ListenAddr: "127.0.0.1:0", TLSCert: junk, TLSKey: junk, BasicFile: junk}),
	)
	if err == nil {
		t.Fatal("Serve started with junk TLS material")
	}
	if status.Code(err) == codes.OK {
		t.Fatal("impossible: nil error had a code")
	}
}

func TestRemoteServeRequiresCompleteConfiguration(t *testing.T) {
	dir := t.TempDir()
	cert, key := generateTestCertificate(t, filepath.Join(dir, "tls"), "127.0.0.1")
	for _, tc := range []struct {
		name string
		cfg  RemoteAccess
	}{
		{"no cert", RemoteAccess{ListenAddr: "127.0.0.1:0", TLSKey: key}},
		{"no key", RemoteAccess{ListenAddr: "127.0.0.1:0", TLSCert: cert}},
		{"no basic file", RemoteAccess{ListenAddr: "127.0.0.1:0", TLSCert: cert, TLSKey: key}},
		{"no address", RemoteAccess{TLSCert: cert, TLSKey: key}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("%s accepted", tc.name)
			}
		})
	}
}

func TestRemoteServeUnauthenticatedAndAdminOnly(t *testing.T) {
	addr, caPath, creds := startRemoteDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Unauthenticated remote attempts are refused (§6).
	anon := dialRemoteTLS(t, addr, caPath, "")
	if _, err := anon.Health(ctx, &gotdv1.HealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous: %v, want Unauthenticated", err)
	}

	// Wrong password: same generic refusal.
	wrong := dialRemoteTLS(t, addr, caPath, basicAuth("client", "hunter2"))
	if _, err := wrong.Health(ctx, &gotdv1.HealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong password: %v, want Unauthenticated", err)
	}

	// Ordinary clients cannot administer remote state (§10).
	client := dialRemoteTLS(t, addr, caPath, creds)
	if _, err := client.AddRepository(ctx, &gotdv1.AddRepositoryRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("client add: %v, want PermissionDenied", err)
	}
}

func TestRemoteServeStatusReportsListener(t *testing.T) {
	addr, caPath, creds := startRemoteDaemon(t)
	client := dialRemoteTLS(t, addr, caPath, creds)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := client.Status(ctx, &gotdv1.StatusRequest{Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion}})
	if err != nil {
		t.Fatalf("status over remote: %v", err)
	}
	if !st.Running {
		t.Fatal("remote status says not running")
	}
	if st.Listen == "" || st.Listen == "local" {
		t.Fatal("status does not name the remote listener")
	}
}

func remoteAddRequest(path, key string) *gotdv1.AddRepositoryRequest {
	return &gotdv1.AddRepositoryRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: key},
		Path:   path,
	}
}

func TestRemoteServeReplayedIdempotencyKey(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "roots")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	pathA := publisherFixture(t, inner, "alpha", "demo")
	pathB := publisherFixture(t, inner, "beta", "demo")

	addr, caPath, _ := startRemoteDaemonRemote(t, func(r *RemoteAccess) {
		r.SourceRoots = []string{inner}
	})
	admin := dialRemoteTLS(t, addr, caPath, basicAuth("admin", "admin-pw"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	r1, err := admin.AddRepository(ctx, remoteAddRequest(pathA, "replay-once"))
	if err != nil {
		t.Fatalf("first add: %v", err)
	}
	if r1.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("first add not ok: %s", r1.GetMessage())
	}
	firstID := r1.GetRepository().GetRepositoryId()

	// The same key with a different payload must replay the first response
	// (§9) instead of registering pathB a second time.
	r2, err := admin.AddRepository(ctx, remoteAddRequest(pathB, "replay-once"))
	if err != nil {
		t.Fatalf("replayed add: %v", err)
	}
	if r2.GetRepository().GetRepositoryId() != firstID {
		t.Fatalf("replay executed again: got %q, want cached %q",
			r2.GetRepository().GetRepositoryId(), firstID)
	}

	lst, err := admin.ListRepositories(ctx, &gotdv1.ListRepositoriesRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion},
	})
	if err != nil {
		t.Fatalf("list after replay: %v", err)
	}
	if len(lst.GetRepositories()) != 1 {
		ids := make([]string, 0, len(lst.GetRepositories()))
		for _, rec := range lst.GetRepositories() {
			ids = append(ids, rec.GetRepositoryId())
		}
		t.Fatalf("replay registered a second repository: %v", ids)
	}
}

func TestRemoteServeAddRestrictedToSourceRoots(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "roots")
	outside := filepath.Join(dir, "elsewhere")
	for _, d := range []string{inner, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	insideRepo := publisherFixture(t, inner, "inside", "demo")
	outsideRepo := publisherFixture(t, outside, "outside", "demo")

	addr, caPath, clientCreds := startRemoteDaemonRemote(t, func(r *RemoteAccess) {
		r.SourceRoots = []string{inner}
	})
	admin := dialRemoteTLS(t, addr, caPath, basicAuth("admin", "admin-pw"))
	client := dialRemoteTLS(t, addr, caPath, clientCreds)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if rep, err := admin.AddRepository(ctx, remoteAddRequest(insideRepo, "inside-1")); err != nil || rep.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("add inside the source root: %v %s", err, rep.GetMessage())
	}
	_, err := admin.AddRepository(ctx, remoteAddRequest(outsideRepo, "outside-1"))
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("add outside the source roots: %v, want PermissionDenied", err)
	}

	// No roots configured: remote add is denied even for admins (§10).
	addr2, ca2, _ := startRemoteDaemon(t)
	admin2 := dialRemoteTLS(t, addr2, ca2, basicAuth("admin", "admin-pw"))
	ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel2()
	if _, err := admin2.AddRepository(ctx2, remoteAddRequest(insideRepo, "no-roots")); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("add without configured roots: %v, want PermissionDenied", err)
	}

	// Ordinary clients can never add, root or not (§10).
	if _, err := client.AddRepository(ctx, remoteAddRequest(insideRepo, "client-add")); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("client add: %v, want PermissionDenied", err)
	}
}

func TestRemoteServeHidesServerPaths(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "roots")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	repo := publisherFixture(t, inner, "hidden", "demo")

	addr, caPath, _ := startRemoteDaemonRemote(t, func(r *RemoteAccess) {
		r.SourceRoots = []string{inner}
	})
	admin := dialRemoteTLS(t, addr, caPath, basicAuth("admin", "admin-pw"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rep, err := admin.AddRepository(ctx, remoteAddRequest(repo, "scrub-1"))
	if err != nil || rep.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("add: %v %s", err, rep.GetMessage())
	}
	if rep.GetRepository().GetSource() != "" {
		t.Fatalf("add reply leaked the server path %q to a remote caller", rep.GetRepository().GetSource())
	}

	lst, err := admin.ListRepositories(ctx, &gotdv1.ListRepositoriesRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion},
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, rec := range lst.GetRepositories() {
		if rec.GetSource() != "" {
			t.Fatalf("list reply leaked the server path %q to a remote caller", rec.GetSource())
		}
	}
}

// TestRemotePruneRootIsLocalOnly keeps server host paths out of the remote
// mutation API. The original Prune RPC remains available for the daemon's own
// cache; selecting an arbitrary local root requires local IPC.
func TestRemotePruneRootIsLocalOnly(t *testing.T) {
	addr, caPath, _ := startRemoteDaemon(t)
	admin := dialRemoteTLS(t, addr, caPath, basicAuth("admin", "admin-pw"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, err := admin.PruneRoot(ctx, &gotdv1.PruneRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: "remote-root"},
		Keep:   1, DryRun: true, CacheRoot: "/server/host/path",
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote PruneRoot: %v, want PermissionDenied", err)
	}
}

func TestRemoteServeRejectsOversizedMessage(t *testing.T) {
	addr, caPath, _ := startRemoteDaemon(t)
	admin := dialRemoteTLS(t, addr, caPath, basicAuth("admin", "admin-pw"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	big := strings.Repeat("x", maxRecvMsgBytes+1024)
	_, err := admin.Prune(ctx, &gotdv1.PruneRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: big},
		Keep:   1,
		DryRun: true,
	})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("oversized message: %v, want ResourceExhausted", err)
	}
	// Bounded damage: the daemon keeps answering normal traffic.
	if _, err := admin.Health(ctx, &gotdv1.HealthRequest{Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion}}); err != nil {
		t.Fatalf("health after oversized message: %v", err)
	}
}
