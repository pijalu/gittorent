// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	crand "crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
	"github.com/pijalu/got/internal/logx"
)

// ErrProtocolMismatch reports a live daemon answering in another protocol
// generation (plan/daemon.md §10): never reused, always named with its
// restart instruction so no command silently switches trust or storage mode.
var ErrProtocolMismatch = errors.New("incompatible daemon protocol")

// Client is a control-protocol client bound to one local endpoint. Reads are
// always allowed; mutations are refused across an incompatible protocol
// version by the server before any state changes.
type Client struct {
	conn *grpc.ClientConn
	raw  gotdv1.DaemonClient
}

// Close releases the connection. The daemon is unaffected.
func (c *Client) Close() error { return c.conn.Close() }

// dialOptions are the transport options for local IPC. The socket lives in a
// user-only directory, so the transport is the OS's own credential boundary;
// explicit TLS applies only to remote endpoints (M24).
func dialOptions() []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}
}

// DialLocal connects to the local daemon endpoint under the state root.
func DialLocal(ctx context.Context, stateDir string) (*Client, error) {
	target, opts, err := dialTarget(stateDir)
	if err != nil {
		return nil, err
	}
	logx.Infof("connecting to local daemon; state=%s", stateDir)
	logx.Debugf("local daemon endpoint=%s", target)
	conn, err := grpc.NewClient(target, append(opts, dialOptions()...)...)
	if err != nil {
		return nil, fmt.Errorf("dial daemon at %s: %w", target, err)
	}
	logx.Tracef("local daemon RPC client ready; endpoint=%s", target)
	return &Client{conn: conn, raw: gotdv1.NewDaemonClient(conn)}, nil
}

// ErrRemoteAddrRequired refuses a remote dial without an endpoint address.
var ErrRemoteAddrRequired = errors.New("remote endpoint address is empty")

// RemoteTarget is the explicitly configured client view of one remote
// daemon: server trust (pinned CA or system roots) and RFC 7617 Basic
// credentials (§6). The password travels only inside the TLS channel.
type RemoteTarget struct {
	Addr     string // host:port of the remote listener
	CACert   string // path to the pinned CA PEM; empty uses the system roots
	User     string
	Password string
}

// DialRemote connects to a remote TLS control endpoint. The server is
// authenticated from the pinned CA (no insecure-skip-verify option exists);
// Basic credentials attach to every call as transport-only metadata.
func DialRemote(ctx context.Context, target RemoteTarget) (*Client, error) {
	if target.Addr == "" {
		return nil, ErrRemoteAddrRequired
	}
	logx.Infof("connecting to remote daemon; address=%s", target.Addr)
	logx.Debugf("remote daemon transport=TLS pinned-ca=%t basic-auth=%t", target.CACert != "", target.User != "" || target.Password != "")
	tlsCfg := remoteTLSConfig()
	tlsCfg.VerifyConnection = verifyRemoteConnection
	if target.CACert != "" {
		pem, err := os.ReadFile(target.CACert)
		if err != nil {
			return nil, fmt.Errorf("read remote CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("remote CA file %s contains no certificates", target.CACert)
		}
		tlsCfg.RootCAs = pool
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg))}
	if target.User != "" || target.Password != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(basicRPCCredentials{
			user: target.User, password: target.Password,
		}))
	}
	conn, err := grpc.NewClient(target.Addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("dial remote daemon at %s: %w", target.Addr, err)
	}
	logx.Tracef("remote daemon RPC client ready; address=%s", target.Addr)
	return &Client{conn: conn, raw: gotdv1.NewDaemonClient(conn)}, nil
}

// basicRPCCredentials carries the RFC 7617 header on every call. It refuses
// plaintext: credentials are sent only inside the authenticated TLS channel.
type basicRPCCredentials struct {
	user     string
	password string
}

func (b basicRPCCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{authorizationHeader: basicAuthorizationHeader(b.user, b.password)}, nil
}

func (b basicRPCCredentials) RequireTransportSecurity() bool { return true }

// header builds a request header carrying this build's protocol version.
func header(idempotency string) *gotdv1.RequestHeader {
	return &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: idempotency}
}

// Health reports the daemon's protocol, version, PID, uptime, and readiness.
// It carries no version gate: a client must be able to discover the server's
// protocol version to diagnose a mismatch.
func (c *Client) Health(ctx context.Context) (*gotdv1.HealthReply, error) {
	return c.HealthWithHeader(ctx, header(""))
}

// HealthWithHeader sends Health with an explicit header (compatibility and
// unknown-field tests use this).
func (c *Client) HealthWithHeader(ctx context.Context, h *gotdv1.RequestHeader) (*gotdv1.HealthReply, error) {
	return c.raw.Health(ctx, &gotdv1.HealthRequest{Header: h})
}

// Status reports the full status snapshot.
func (c *Client) Status(ctx context.Context) (*gotdv1.StatusReply, error) {
	return c.raw.Status(ctx, &gotdv1.StatusRequest{Header: header("")})
}

// Statistics reports cumulative counters and live gauges.
func (c *Client) Statistics(ctx context.Context) (*gotdv1.StatisticsReply, error) {
	return c.raw.Statistics(ctx, &gotdv1.StatisticsRequest{Header: header("")})
}

// Stop performs a graceful drain with a bounded grace period in seconds.
func (c *Client) Stop(ctx context.Context, graceSeconds int32) (*gotdv1.StopReply, error) {
	return c.StopWithHeader(ctx, header(""), graceSeconds)
}

// StopWithHeader sends Stop with an explicit header: the server gates this
// mutation on protocol version before draining.
func (c *Client) StopWithHeader(ctx context.Context, h *gotdv1.RequestHeader, graceSeconds int32) (*gotdv1.StopReply, error) {
	return c.raw.Stop(ctx, &gotdv1.StopRequest{Header: h, GraceSeconds: graceSeconds})
}

// ListRepositories lists the registry snapshot.
func (c *Client) ListRepositories(ctx context.Context) (*gotdv1.ListRepositoriesReply, error) {
	return c.raw.ListRepositories(ctx, &gotdv1.ListRepositoriesRequest{Header: header("")})
}

// AddRepository registers one local source path and schedules its recovery.
func (c *Client) AddRepository(ctx context.Context, path string) (*gotdv1.RepositoryReply, error) {
	return c.raw.AddRepository(ctx, &gotdv1.AddRepositoryRequest{Header: header(idempotencyKey()), Path: path})
}

// RemoveRepository unregisters one repository; it deletes nothing on disk.
func (c *Client) RemoveRepository(ctx context.Context, repositoryID string) (*gotdv1.RepositoryReply, error) {
	return c.raw.RemoveRepository(ctx, &gotdv1.RemoveRepositoryRequest{Header: header(idempotencyKey()), RepositoryId: repositoryID})
}

// RescanRepository re-examines one record (all records when id is empty).
func (c *Client) RescanRepository(ctx context.Context, repositoryID string) (*gotdv1.JobReply, error) {
	return c.raw.RescanRepository(ctx, &gotdv1.RescanRepositoryRequest{Header: header(idempotencyKey()), RepositoryId: repositoryID})
}

// ShowRepository returns one registry record by ID. The protocol has no
// dedicated RPC for this by design: one record is a filtered read.
func (c *Client) ShowRepository(ctx context.Context, repositoryID string) (*gotdv1.Repository, error) {
	list, err := c.raw.ListRepositories(ctx, &gotdv1.ListRepositoriesRequest{Header: header("")})
	if err != nil {
		return nil, err
	}
	for _, rec := range list.GetRepositories() {
		if rec.GetRepositoryId() == repositoryID || rec.GetUri() == repositoryID {
			return rec, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrNotFound, repositoryID)
}

// CodeOK is the wire code every successful mutation carries.
func CodeOK() gotdv1.ErrorCode { return gotdv1.ErrorCode_ERROR_CODE_OK }

// Pull schedules one daemon-local fetch/verify/materialize job and returns
// its job handle. It never mutates a caller checkout.
func (c *Client) Pull(ctx context.Context, locator string) (*gotdv1.JobReply, error) {
	return c.raw.Pull(ctx, &gotdv1.PullRequest{Header: header(idempotencyKey()), Locator: locator})
}

// Publish stages, verifies, and resumes publication of one registered source
// as a daemon job. pointerOut must stay empty: pointer regeneration belongs
// to `got publish` in the publisher checkout.
func (c *Client) Publish(ctx context.Context, repositoryID, pointerOut string) (*gotdv1.JobReply, error) {
	return c.raw.Publish(ctx, &gotdv1.PublishRequest{
		Header:       header(idempotencyKey()),
		RepositoryId: repositoryID,
		PointerOut:   pointerOut,
	})
}

// GetJob queries one job by ID.
func (c *Client) GetJob(ctx context.Context, jobID string) (*gotdv1.JobReply, error) {
	return c.raw.GetJob(ctx, &gotdv1.GetJobRequest{Header: header(""), JobId: jobID})
}

// ListJobs lists the retained jobs, newest first.
func (c *Client) ListJobs(ctx context.Context) (*gotdv1.ListJobsReply, error) {
	return c.raw.ListJobs(ctx, &gotdv1.ListJobsRequest{Header: header("")})
}

// CancelJob cancels one job: queued jobs never run, running jobs stop.
func (c *Client) CancelJob(ctx context.Context, jobID string) (*gotdv1.JobReply, error) {
	return c.raw.CancelJob(ctx, &gotdv1.CancelJobRequest{Header: header(idempotencyKey()), JobId: jobID})
}

// WatchJob streams one job's progress events until its terminal event.
func (c *Client) WatchJob(ctx context.Context, jobID string, afterSequence int64) (grpc.ServerStreamingClient[gotdv1.JobEvent], error) {
	return c.raw.WatchJob(ctx, &gotdv1.WatchJobRequest{
		Header:        header(""),
		JobId:         jobID,
		AfterSequence: afterSequence,
	})
}

// PruneCache asks the daemon to run one coordinated prune of its startup cache.
func (c *Client) PruneCache(ctx context.Context, keep int, dryRun bool) (*gotdv1.PruneReply, error) {
	return c.raw.Prune(ctx, &gotdv1.PruneRequest{Header: header(idempotencyKey()), Keep: int32(keep), DryRun: dryRun})
}

// PruneCacheRoot asks a local daemon to prune exactly the selected cache.
// It deliberately uses a separate RPC: an older daemon answers Unimplemented
// rather than ignoring an unknown root field and pruning the wrong directory.
func (c *Client) PruneCacheRoot(ctx context.Context, cacheRoot string, keep int, dryRun bool) (*gotdv1.PruneReply, error) {
	return c.raw.PruneRoot(ctx, &gotdv1.PruneRequest{
		Header: header(idempotencyKey()), Keep: int32(keep), DryRun: dryRun, CacheRoot: cacheRoot,
	})
}

// ReceivePack opens one push session (§12): the caller streams receive-pack
// protocol frames after its header, and the daemon streams the advertisement
// and status bytes back. The header frame's idempotency key is the retry
// identity that attaches to an already accepted push.
func (c *Client) ReceivePack(ctx context.Context) (gotdv1.Publisher_ReceivePackClient, error) {
	return gotdv1.NewPublisherClient(c.conn).ReceivePack(ctx)
}

// idempotencyKey builds a key for one mutation attempt.
func idempotencyKey() string {
	var b [8]byte
	if _, err := crand.Read(b[:]); err != nil {
		return fmt.Sprintf("cli-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// tryHealth returns nil only when a compatible, ready daemon answers within
// the local dial timeout.
func tryHealth(stateDir string) (*gotdv1.HealthReply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	h, err := c.Health(ctx)
	if err != nil {
		return nil, err
	}
	if !h.Ready {
		return nil, fmt.Errorf("daemon at %s is starting up or degraded", stateDir)
	}
	logx.Debugf("local daemon ready; pid=%d version=%s protocol=%d", h.Pid, h.Version, h.Protocol)
	if h.Protocol != ProtocolVersion {
		// A different protocol generation is exactly the case §10 names: not
		// reused, and the error is the upgrade/restart instruction itself.
		return nil, fmt.Errorf("%w: daemon at %s speaks protocol %d, want %d; stop it with 'got daemon stop' and start it again with this build", ErrProtocolMismatch, stateDir, h.Protocol, ProtocolVersion)
	}
	return h, nil
}

// waitForReady polls the local endpoint until a ready daemon answers or the
// deadline expires.
func waitForReady(stateDir string, timeout time.Duration) (*gotdv1.HealthReply, error) {
	deadline := time.Now().Add(timeout)
	for {
		if h, err := tryHealth(stateDir); err == nil {
			return h, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("daemon at %s did not become ready within %s", stateDir, timeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tryStatus is tryHealth's richer sibling: callers that need live detail the
// health reply does not carry (swarm addresses, registry counts) get it from
// the same liveness contract — a compatible, ready local daemon, or an error.
func tryStatus(stateDir string) (*gotdv1.StatusReply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	st, err := c.Status(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Running {
		return nil, fmt.Errorf("daemon at %s is draining", stateDir)
	}
	return st, nil
}
