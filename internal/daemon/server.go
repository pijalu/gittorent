// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package daemon implements the got control daemon: a long-lived ordinary
// peer that owns seeding and transfer lifecycle for every repository got
// knows. It is not a repository authority, tracker, or central index; the
// public swarm remains read-only outside the separately authorized
// receive-pack extension.
//
// The local server is started automatically (detached re-execution of the
// same binary) and has no idle shutdown; a remote server is always started
// explicitly by its operator with the normal CLI. See docs/plan/daemon.md.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pijalu/got/internal/fetch"
	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
	"github.com/pijalu/got/internal/pointer"
	"github.com/pijalu/got/internal/publish"
	"github.com/pijalu/got/internal/state"
	"github.com/pijalu/got/internal/transfer"
	"github.com/pijalu/got/internal/version"
)

// maxRecvMsgBytes bounds one control message. Control messages are small by
// design: pack and mirror bytes never cross gRPC.
const maxRecvMsgBytes = 1 << 20

// maxConcurrentStreams bounds simultaneous client streams per server.
const maxConcurrentStreams = 64

// maxStopGraceSeconds bounds the graceful-drain grace period.
const maxStopGraceSeconds = 60

// defaultStopGraceSeconds is the drain period used when the caller does not
// name one (signals, unbounded Stop requests).
const defaultStopGraceSeconds = 10

// Serve runs the foreground daemon until a graceful drain completes: a Stop
// RPC, SIGINT/SIGTERM, or context cancellation. It binds the control
// endpoint, owns the shared transfer engine, recovers state (registry, seed
// sources), writes daemon.json/daemon.pid, and only then answers health.
// Startup failures return an error and leave no endpoint or PID file behind.
func Serve(ctx context.Context, root string, opts ...ServeOption) error {
	l, err := PrepareState(root)
	if err != nil {
		return err
	}
	listener, removeEndpoint, err := localListener(root)
	if err != nil {
		// A live daemon owns the endpoint; say so instead of a raw bind error.
		if _, herr := tryHealth(root); herr == nil {
			return fmt.Errorf("control endpoint %s is in use: a daemon is already running (`got daemon status`)", l.Socket)
		}
		return fmt.Errorf("bind control endpoint %s: %w", l.Socket, err)
	}
	srv, err := newServer(root, opts...)
	if err != nil {
		_ = listener.Close()
		removeEndpoint()
		return err
	}
	closeRemote, err := openRemoteIfConfigured(srv, opts)
	if err != nil {
		_ = srv.engine.Close()
		_ = listener.Close()
		removeEndpoint()
		return err
	}
	defer closeRemote()
	return serveUntilStopped(ctx, root, srv, listener, removeEndpoint)
}

// openRemoteIfConfigured opens the explicit opt-in remote listener (§6). It
// serves the same Daemon implementation but through TLS with the Basic
// interceptors, a bounded connection count, and handshake deadlines. It
// binds before the daemon is ready, so a failed remote setup fails the whole
// startup: a daemon that promised remote access must not silently start
// without it. The returned closer releases the listener.
func openRemoteIfConfigured(srv *server, opts []ServeOption) (func(), error) {
	resolved := serveOptions(opts)
	if resolved.remote == nil {
		return func() {}, nil
	}
	r := *resolved.remote
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("remote access: %w", err)
	}
	rgs, rln, actual, closeRemote, rerr := openRemoteListener(r, srv)
	if rerr != nil {
		return nil, fmt.Errorf("remote listener: %w", rerr)
	}
	srv.remoteListen = actual
	srv.remoteGS, srv.remoteLn = rgs, rln
	return closeRemote, nil
}

// serveUntilStopped runs both control planes until a stop request, a signal,
// or a listener failure, then drains and releases the endpoint.
func serveUntilStopped(ctx context.Context, root string, srv *server, listener net.Listener, removeEndpoint func()) error {
	if err := srv.recoverState(); err != nil {
		_ = srv.engine.Close()
		_ = listener.Close()
		removeEndpoint()
		return err
	}
	if err := srv.persist(); err != nil {
		_ = srv.engine.Close()
		_ = listener.Close()
		removeEndpoint()
		return err
	}
	stopWorkers := startWorkers(srv, ctx)
	defer stopWorkers()

	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxRecvMsgBytes),
		grpc.MaxConcurrentStreams(maxConcurrentStreams),
	)
	gotdv1.RegisterDaemonServer(grpcServer, srv)
	// Local receive-pack: the local plane serves the host's own publisher
	// repositories; the trust boundary is the local IPC endpoint, exactly
	// like every other control RPC (§12.1).
	gotdv1.RegisterPublisherServer(grpcServer, srv)
	srv.stopCh = make(chan int, 1)

	serveErr := make(chan error, 1)
	go func() { serveErr <- grpcServer.Serve(listener) }()
	if srv.remoteGS != nil {
		go func() { serveErr <- srv.remoteGS.Serve(srv.remoteLn) }()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	stopping := false
	for !stopping {
		select {
		case grace := <-srv.stopCh:
			stopping = true
			drain(grpcServer, grace)
			drain(srv.remoteGS, grace)
		case <-sigCh:
			stopping = true
			drain(grpcServer, defaultStopGraceSeconds)
			drain(srv.remoteGS, defaultStopGraceSeconds)
		case <-ctx.Done():
			stopping = true
			drain(grpcServer, defaultStopGraceSeconds)
			drain(srv.remoteGS, defaultStopGraceSeconds)
		case err := <-serveErr:
			// The listener died beneath us; fall through to cleanup.
			_ = err
			stopping = true
		}
	}

	_ = listener.Close()
	removeEndpoint()
	// The counters flush lands before the engine closes: after Close the
	// live deltas are gone. The engine is closed last, after the control
	// plane stopped asking it to do work: a drain stops announcing new work
	// before torrents close (§5).
	flushErr := srv.flushCounters()
	closeErr := srv.engine.Close()
	return errors.Join(closeErr, flushErr, ClearPID(root))
}

// countersFlushInterval bounds how much a hard crash can lose of the
// cumulative byte counters.
const countersFlushInterval = 30 * time.Second

// startWorkers launches the job dispatcher (§9) and the counters flusher;
// the returned func stops both. Jobs are cancelled through their contexts,
// so a drain never leaves work running behind the control plane's back.
func startWorkers(srv *server, ctx context.Context) func() {
	jobCtx, stopJobs := context.WithCancel(ctx)
	go srv.jobs.Serve(jobCtx)
	flushDone := make(chan struct{})
	go flushCountersLoop(srv, ctx, flushDone)
	return func() {
		stopJobs()
		close(flushDone)
	}
}

// flushCountersLoop rewrites counters.json periodically. It reports nothing:
// a failed flush is retried on the next tick and at the drain.
func flushCountersLoop(srv *server, ctx context.Context, done <-chan struct{}) {
	ticker := time.NewTicker(countersFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			_ = srv.flushCounters()
		}
	}
}

// drain stops accepting new calls and waits for active calls to finish
// within the bounded grace period, then forces the rest. M20 has no active
// transfer jobs, so the bound is the safety net for slow clients only.
func drain(gs *grpc.Server, graceSeconds int) {
	if gs == nil {
		return
	}
	if graceSeconds <= 0 || graceSeconds > maxStopGraceSeconds {
		graceSeconds = defaultStopGraceSeconds
	}
	done := make(chan struct{})
	go func() {
		gs.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Duration(graceSeconds) * time.Second):
		gs.Stop()
	}
}

// server implements gotdv1.DaemonServer for one foreground daemon.
type server struct {
	gotdv1.UnimplementedDaemonServer
	gotdv1.UnimplementedPublisherServer

	root     string
	start    time.Time
	stopCh   chan int
	mu       sync.Mutex
	stopping bool

	// engine owns every torrent this daemon serves; reg is the durable
	// registry of the sources those torrents come from.
	engine *transfer.Engine
	reg    *Registry
	// jobs schedules pull/publish work (§9): bounded active and queued work
	// with reconnectable progress streams.
	jobs *jobManager
	// seedMu guards seeds; seeds maps a record ID to the metainfos the
	// engine currently serves for that record.
	seedMu sync.Mutex
	seeds  map[string][][]byte
	// cacheRoot is the owned local cache root: the engine's own download
	// directory is its chunk directory.
	cacheRoot string
	// trackers are the operator-configured announce tiers (daemon start
	// --tracker): merged into every torrent the engine mounts and recorded in
	// daemon.json so status can show what is in force.
	trackers   [][]string
	noTrackers bool
	// countersPath and the counters base are the restart-persistent byte
	// counters (counters.json); live deltas come from the engine. The base
	// is loaded once at startup and guarded by mu afterwards.
	countersPath string
	countersUp   int64
	countersDown int64
	// remoteListen is the remote endpoint this daemon serves, or empty when
	// remote access is disabled. Status and daemon.json report it (§8).
	remoteListen string
	remoteGS     *grpc.Server
	remoteLn     net.Listener
	// pushSems bounds concurrent receive-pack sessions per repository and
	// globally (§12.2).
	pushSems *pushSessions
	// pushPolicy is the resolved receive-pack write policy (§12.1).
	pushPolicy pushPolicy
	// finalizeHook, when set, fails the finalize phase of one push: recovery
	// tests use it to crash a session exactly past the commit point. Test-only.
	finalizeHook func() error
}

// serveOpts is the resolved Serve configuration; tests override pieces of it.
type serveOpts struct {
	cacheRoot  string
	listen     string
	public     bool
	remote     *RemoteAccess
	push       *pushPolicy
	trackers   [][]string
	noTrackers bool
}

// ServeOption adjusts one daemon startup.
type ServeOption func(*serveOpts)

// WithRemote enables the remote TLS listener (plan/daemon.md §6). The
// configuration must be complete; Serve refuses to start a partial one.
func WithRemote(cfg RemoteAccess) ServeOption {
	return func(o *serveOpts) { o.remote = &cfg }
}

// WithCacheRoot pins the daemon's cache root instead of resolving the user's
// default. Tests use it for isolation.
func WithCacheRoot(dir string) ServeOption {
	return func(o *serveOpts) { o.cacheRoot = dir }
}

// WithPushPolicy pins the receive-pack write policy (§12.1): namespaces are
// always the published ones, and an operator may only loosen deletes and
// non-fast-forward updates or tighten the pack bound. Tests use it to pin a
// small pack bound.
func WithPushPolicy(policy pushPolicy) ServeOption {
	return func(o *serveOpts) { o.push = &policy }
}

// WithTrackers pins the announce URL tiers (BEP 12) the daemon merges into
// every torrent it mounts. Empty keeps the daemon trackerless; the URLs have
// been validated by the caller (the CLI flag path).
func WithTrackers(trackers [][]string) ServeOption {
	return func(o *serveOpts) { o.trackers = trackers }
}

// WithNoTrackers disables every tracker carrier without disabling DHT.
func WithNoTrackers() ServeOption {
	return func(o *serveOpts) { o.noTrackers = true }
}

// newServer builds the server with its transfer engine. The engine's socket
// is open before recoverState runs, so recovery can seed immediately.
func newServer(root string, opts ...ServeOption) (*server, error) {
	o := serveOpts{}
	for _, opt := range opts {
		opt(&o)
	}
	cacheRoot := o.cacheRoot
	if cacheRoot == "" {
		var err error
		cacheRoot, err = fetch.DefaultCacheRoot()
		if err != nil {
			return nil, fmt.Errorf("resolve cache root: %w", err)
		}
	}
	engine, err := transfer.New(transfer.Config{
		DataDir:    fetch.ChunkDir(cacheRoot),
		ListenAddr: o.listen,
		Public:     o.public,
		Trackers:   o.trackers,
		NoTrackers: o.noTrackers,
	})
	if err != nil {
		return nil, fmt.Errorf("start transfer engine: %w", err)
	}
	countersPath := NewLayout(root).Counters
	baseUp, baseDown, _ := loadCounters(countersPath)
	return &server{
		root:         root,
		start:        time.Now(),
		engine:       engine,
		jobs:         newJobManager(defaultJobLimits),
		seeds:        make(map[string][][]byte),
		cacheRoot:    cacheRoot,
		trackers:     o.trackers,
		noTrackers:   o.noTrackers,
		countersPath: countersPath,
		countersUp:   baseUp,
		countersDown: baseDown,
		pushSems:     newPushSessions(),
		pushPolicy:   mergePushPolicy(o.push),
	}, nil
}

// mergePushPolicy clamps the configured policy onto the defaults: bounds can
// only shrink, and the deny flags carry through untouched.
func mergePushPolicy(cfg *pushPolicy) pushPolicy {
	policy := defaultPushPolicy()
	if cfg == nil {
		return policy
	}
	policy.AllowDeletes = cfg.AllowDeletes
	policy.AllowNonFastForward = cfg.AllowNonFastForward
	if cfg.MaxPackBytes > 0 && cfg.MaxPackBytes < policy.MaxPackBytes {
		policy.MaxPackBytes = cfg.MaxPackBytes
	}
	return policy
}

// recoverState validates the on-disk state, loads the registry, checks every
// source, and re-seeds what each verified source still offers (§3). Sources
// that fail are marked degraded, never silently forgotten, and never stop the
// daemon from serving the sources that do work.
func (s *server) recoverState() error {
	_, err := LoadConfig(s.root)
	if err != nil && !errors.Is(err, ErrNoState) {
		// A corrupt or unsupported state file is not silently replaced: the
		// operator decides what happens to state this build cannot interpret.
		return fmt.Errorf("existing daemon state: %w", err)
	}
	reg, err := OpenRegistry(NewLayout(s.root).Registry)
	if err != nil {
		return fmt.Errorf("open registry: %w", err)
	}
	s.reg = reg
	if err := reg.CheckSources(); err != nil {
		return fmt.Errorf("check registered sources: %w", err)
	}
	if err := s.reconcileInterruptedPushes(); err != nil {
		return err
	}
	for _, rec := range reg.List() {
		s.recoverRecord(&rec)
	}
	return nil
}

// reconcileInterruptedPushes resolves records left behind by crashed
// receive-pack sessions before anything re-seeds, so a half-finished push
// either completes or degrades its repository before the swarm serves it
// (§12.3).
func (s *server) reconcileInterruptedPushes() error {
	if err := s.reconcilePushTransactions(); err != nil {
		return fmt.Errorf("reconcile interrupted pushes: %w", err)
	}
	return nil
}

// recoverRecord re-verifies and re-seeds one registered source. A record's
// seeding failure degrades the record; it never fails the daemon, because one
// bad source must not take down the seeds of every other repository.
func (s *server) recoverRecord(rec *Repository) {
	if !rec.Enabled {
		return
	}
	if err := s.seedRecord(rec); err != nil {
		_ = s.reg.MarkResult(rec.ID, err)
	}
}

// seedRecord enumerates a source's verified candidates and hands each one to
// the engine, seeding publisher data in place and cache data from the owned
// cache. Idempotent: re-seeding what the engine already serves only counts
// another holder, and restarts never mint new info-hashes (§3).
func (s *server) seedRecord(rec *Repository) error {
	root, metainfos, err := s.sourceTorrents(rec)
	if err != nil {
		return err
	}
	if rec.Kind == KindCache {
		// Refresh the observed repository names; the registry keeps them for
		// status output without ever treating a path as an identity.
		if names, err := cacheRepositoryNames(rec.Source); err == nil {
			_ = s.reg.RefreshRepositories(rec.ID, names)
		}
	}
	seeded := make([][]byte, 0, len(metainfos))
	var firstErr error
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, mi := range metainfos {
		if _, err := s.engine.Seed(ctx, root, mi); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("seed from %s: %w", root, err)
			}
			continue
		}
		seeded = append(seeded, mi)
	}
	s.seedMu.Lock()
	existing := s.seeds[rec.ID]
	s.seeds[rec.ID] = append(existing, seeded...)
	s.seedMu.Unlock()
	if firstErr != nil {
		return firstErr
	}
	return s.reg.MarkResult(rec.ID, nil)
}

// sourceTorrents maps one record to its seeding root and verified metainfos.
func (s *server) sourceTorrents(rec *Repository) (string, [][]byte, error) {
	switch rec.Kind {
	case KindPublisher:
		mis, err := PublisherTorrents(rec.Source)
		return publish.DataDir(state.PublisherDir(rec.Source)), mis, err
	case KindCache:
		mis, err := CacheTorrents(rec.Source)
		return fetch.ChunkDir(rec.Source), mis, err
	default:
		return "", nil, fmt.Errorf("unknown source kind %q", rec.Kind)
	}
}

// releaseRecord stops serving every torrent a record contributed, without
// touching the bytes on disk: unregistering never deletes content (§3).
func (s *server) releaseRecord(id string) {
	s.seedMu.Lock()
	metainfos := s.seeds[id]
	delete(s.seeds, id)
	s.seedMu.Unlock()
	for _, mi := range metainfos {
		_ = s.engine.Unseed(mi)
	}
}

// persist writes the identity files. PID and config are written only after
// the listener is bound, so their presence is meaningful.
func (s *server) persist() error {
	listen := "local"
	if s.remoteListen != "" {
		listen = s.remoteListen
	}
	cfg := Config{
		Format:       FormatVersion,
		Protocol:     ProtocolVersion,
		Version:      version.String(),
		Listen:       listen,
		StartedAt:    time.Now().Unix(),
		PID:          os.Getpid(),
		DownloadJobs: 4,
		SeedLimit:    16,
		RemoteOn:     s.remoteListen != "",
		Trackers:     pointer.TrackerTiers(s.trackers),
		NoTrackers:   s.noTrackers,
	}
	if err := SaveConfig(s.root, &cfg); err != nil {
		return fmt.Errorf("write daemon.json: %w", err)
	}
	return WritePID(s.root, os.Getpid())
}

// checkVersion gates mutations on protocol compatibility. Reads (Health,
// Status, Statistics) skip the gate so a mismatched client can always
// diagnose the daemon's version before anything is refused.
func checkVersion(h *gotdv1.RequestHeader) error {
	if h.GetProtocol() != ProtocolVersion {
		return status.Errorf(codes.FailedPrecondition,
			"protocol version mismatch: client %d, daemon %d; upgrade the client",
			h.GetProtocol(), ProtocolVersion)
	}
	return nil
}

// protoCode maps a registry/recovery error to its stable outcome code.
func protoCode(err error) gotdv1.ErrorCode {
	switch {
	case errors.Is(err, ErrNotFound):
		return gotdv1.ErrorCode_ERROR_CODE_NOT_FOUND
	case errors.Is(err, ErrBadSource), errors.Is(err, ErrBadRegistry):
		return gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
	default:
		return gotdv1.ErrorCode_ERROR_CODE_INTERNAL
	}
}

func (s *server) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

func (s *server) Health(ctx context.Context, req *gotdv1.HealthRequest) (*gotdv1.HealthReply, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &gotdv1.HealthReply{
		Protocol:      ProtocolVersion,
		Version:       version.String(),
		Pid:           int32(os.Getpid()),
		UptimeSeconds: int64(time.Since(s.start).Seconds()),
		Ready:         !s.isStopping(),
	}, nil
}

func (s *server) Status(ctx context.Context, req *gotdv1.StatusRequest) (*gotdv1.StatusReply, error) {
	running := !s.isStopping()
	registry := &gotdv1.RegistrySummary{}
	jobs := &gotdv1.JobsSummary{}
	if s.jobs != nil {
		active, queued := s.jobs.Counts()
		jobs.Active = int32(active)
		jobs.Queued = int32(queued)
	}
	if s.isStopping() || s.reg == nil {
		registry = nil
		if registry == nil {
			registry = &gotdv1.RegistrySummary{}
		}
	} else {
		records := s.reg.List()
		registry.Repositories = int32(len(records))
		for _, rec := range records {
			if rec.Degraded {
				registry.Degraded++
			}
		}
	}
	listen := "local"
	if s.remoteListen != "" {
		listen = s.remoteListen
	}
	return &gotdv1.StatusReply{
		Running:       running,
		Pid:           int32(os.Getpid()),
		Version:       version.String(),
		Endpoint:      listen,
		UptimeSeconds: int64(time.Since(s.start).Seconds()),
		Listen:        listen,
		Registry:      registry,
		Jobs:          jobs,
		SwarmAddrs:    s.engine.Addrs(),
	}, nil
}

func (s *server) Statistics(ctx context.Context, req *gotdv1.StatisticsRequest) (*gotdv1.StatisticsReply, error) {
	reply := &gotdv1.StatisticsReply{}
	if s.reg != nil {
		reply.Repositories = int32(len(s.reg.List()))
	}
	// Torrent and peer gauges come from the engine; byte counters are
	// cumulative across restarts: the counters.json base plus the engine's
	// live deltas since this process started (M24).
	up, down := s.engineTotals()
	s.mu.Lock()
	up += s.countersUp
	down += s.countersDown
	s.mu.Unlock()
	for _, hash := range s.engine.Hashes() {
		reply.Torrents++
		reply.ActivePeers += int32(s.engine.ActivePeers(hash))
	}
	reply.VerifiedBytesUploaded = up
	reply.VerifiedBytesDownloaded = down
	reply.Announces = int64(len(s.engine.Hashes()))
	// The tracker gauge answers "is tracker announcing live here": mounted
	// torrents that carry announce URLs. The announce schedule itself is the
	// client library's (plan/tracker.md §6).
	reply.TrackerAnnouncing = s.engine.TrackerAnnouncing()
	return reply, nil
}

// flatTrackers is the configured announce tiers collapsed into one flat URL
// list, the shape a magnet link's tr hints carry. Order-preserving, deduped.
func (s *server) flatTrackers() []string {
	var out []string
	seen := make(map[string]bool)
	for _, tier := range pointer.TrackerTiers(s.trackers) {
		for _, url := range tier {
			if !seen[url] {
				seen[url] = true
				out = append(out, url)
			}
		}
	}
	return out
}

// engineTotals sums the engine's live byte counters across every torrent.
func (s *server) engineTotals() (uploaded, downloaded int64) {
	for _, hash := range s.engine.Hashes() {
		uploaded += s.engine.Uploaded(hash)
		downloaded += s.engine.Downloaded(hash)
	}
	return uploaded, downloaded
}

// flushCounters rewrites counters.json with the persisted base plus the
// engine's live deltas. It never mutates the base: the base only changes
// when the next process loads the file at startup.
func (s *server) flushCounters() error {
	up, down := s.engineTotals()
	s.mu.Lock()
	up += s.countersUp
	down += s.countersDown
	s.mu.Unlock()
	return saveCountersAtomic(s.countersPath, up, down)
}

func (s *server) Stop(ctx context.Context, req *gotdv1.StopRequest) (*gotdv1.StopReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	s.mu.Lock()
	already := s.stopping
	s.stopping = true
	s.mu.Unlock()
	if already {
		return &gotdv1.StopReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK, Message: "already draining"}, nil
	}
	// Non-blocking: Serve owns the drain; a full channel would mean it is
	// already draining, which the flag above covers.
	select {
	case s.stopCh <- int(req.GetGraceSeconds()):
	default:
	}
	return &gotdv1.StopReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK}, nil
}

// protoRepository renders one registry record for the wire. Source stays: a
// local caller may see it; the remote server strips it before replying (§3).
func protoRepository(rec Repository) *gotdv1.Repository {
	return &gotdv1.Repository{
		RepositoryId: rec.ID,
		Uri:          rec.URI,
		Source:       rec.Source,
		Enabled:      rec.Enabled,
		Degraded:     rec.Degraded,
		LastError:    rec.LastError,
		Kind:         rec.Kind,
		Repository:   rec.Repository,
		Repositories: rec.Repositories,
	}
}

func (s *server) ListRepositories(ctx context.Context, req *gotdv1.ListRepositoriesRequest) (*gotdv1.ListRepositoriesReply, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reply := &gotdv1.ListRepositoriesReply{}
	if s.reg == nil {
		return reply, nil
	}
	for _, rec := range s.reg.List() {
		reply.Repositories = append(reply.Repositories, protoRepository(rec))
	}
	return reply, nil
}

func (s *server) AddRepository(ctx context.Context, req *gotdv1.AddRepositoryRequest) (*gotdv1.RepositoryReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.isStopping() {
		return nil, status.Error(codes.Unavailable, "daemon is draining")
	}
	path := req.GetPath()
	if path == "" {
		return nil, status.Error(codes.InvalidArgument, "add needs a local source path")
	}
	if s.reg == nil {
		return nil, status.Error(codes.Internal, "registry is not loaded")
	}
	rec, err := s.reg.AddPath(path)
	if err != nil {
		return &gotdv1.RepositoryReply{Code: protoCode(err), Message: err.Error()}, nil
	}
	// Registration schedules verified torrent recovery (§3): seed what this
	// source offers right now, before the reply goes out, so the record never
	// claims seeding it cannot do.
	if err := s.seedRecord(rec); err != nil {
		// The record stands; recovery reported a partial failure. Mark it so
		// status shows the degraded state instead of a healthy lie.
		_ = s.reg.MarkResult(rec.ID, err)
	}
	fresh, _ := s.reg.Get(rec.ID)
	return &gotdv1.RepositoryReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK, Repository: protoRepository(fresh)}, nil
}

func (s *server) RemoveRepository(ctx context.Context, req *gotdv1.RemoveRepositoryRequest) (*gotdv1.RepositoryReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.reg == nil {
		return nil, status.Error(codes.Internal, "registry is not loaded")
	}
	rec, err := s.reg.Remove(req.GetRepositoryId())
	if err != nil {
		return &gotdv1.RepositoryReply{Code: protoCode(err), Message: err.Error()}, nil
	}
	// Unregistering stops serving its torrents; it deletes nothing.
	go s.releaseRecord(rec.ID)
	return &gotdv1.RepositoryReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK, Repository: protoRepository(*rec)}, nil
}

func (s *server) RescanRepository(ctx context.Context, req *gotdv1.RescanRepositoryRequest) (*gotdv1.JobReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.reg == nil {
		return nil, status.Error(codes.Internal, "registry is not loaded")
	}
	id := req.GetRepositoryId()
	targets := s.reg.List()
	if id != "" {
		rec, ok := s.reg.Get(id)
		if !ok {
			return &gotdv1.JobReply{Code: gotdv1.ErrorCode_ERROR_CODE_NOT_FOUND, Message: "unknown repository " + id}, nil
		}
		targets = []Repository{rec}
	}
	var firstErr error
	for i := range targets {
		if err := s.seedRecord(&targets[i]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return &gotdv1.JobReply{Code: gotdv1.ErrorCode_ERROR_CODE_INTERNAL, Message: firstErr.Error(), State: gotdv1.JobState_JOB_STATE_FAILED}, nil
	}
	return &gotdv1.JobReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK, State: gotdv1.JobState_JOB_STATE_DONE}, nil
}

func (s *server) Prune(ctx context.Context, req *gotdv1.PruneRequest) (*gotdv1.PruneReply, error) {
	if req.GetCacheRoot() != "" {
		return &gotdv1.PruneReply{
			Code: gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: "cache_root requires the local PruneRoot RPC",
		}, nil
	}
	return s.prune(ctx, req, "")
}

// PruneRoot is the local-IPC prune entry point. Keeping it separate from the
// original Prune RPC makes old daemons fail closed as Unimplemented when a new
// CLI names --cache; they cannot silently ignore the root and prune another.
func (s *server) PruneRoot(ctx context.Context, req *gotdv1.PruneRequest) (*gotdv1.PruneReply, error) {
	if req.GetCacheRoot() == "" {
		return &gotdv1.PruneReply{
			Code: gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: "PruneRoot requires cache_root",
		}, nil
	}
	return s.prune(ctx, req, req.GetCacheRoot())
}

func (s *server) prune(ctx context.Context, req *gotdv1.PruneRequest, cacheRoot string) (*gotdv1.PruneReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.isStopping() {
		return nil, status.Error(codes.Unavailable, "daemon is draining")
	}
	keep := int(req.GetKeep())
	if keep < 1 {
		return &gotdv1.PruneReply{Code: gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: "keep must be at least 1"}, nil
	}
	res, err := s.PruneCache(ctx, cacheRoot, keep, req.GetDryRun())
	if err != nil {
		return &gotdv1.PruneReply{Code: gotdv1.ErrorCode_ERROR_CODE_INTERNAL, Message: err.Error()}, nil
	}
	reply := &gotdv1.PruneReply{Code: gotdv1.ErrorCode_ERROR_CODE_OK, RemovedBytes: res.Bytes}
	for _, removal := range res.Removals {
		reply.RemovedPaths = append(reply.RemovedPaths, removal.Path)
		reply.Removals = append(reply.Removals, &gotdv1.PruneRemoval{
			Path: removal.Path, Bytes: removal.Bytes, Reason: removal.Reason,
		})
	}
	for repository, sequences := range res.Kept {
		reply.Kept = append(reply.Kept, &gotdv1.PruneKept{Repository: repository, Sequences: sequences})
	}
	return reply, nil
}
