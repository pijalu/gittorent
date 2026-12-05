// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pijalu/got/internal/daemon"
	"github.com/pijalu/got/internal/fetch"
	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
	"github.com/pijalu/got/internal/logx"
	"github.com/pijalu/got/internal/version"
)

// runDaemon dispatches `got daemon ...`.
func runDaemon(args []string) error {
	args = consumeLeadingVerbosity(args)
	if len(args) == 0 {
		_ = printCommandHelp(os.Stderr, "daemon")
		return errors.New("no daemon command given")
	}
	switch args[0] {
	case "start":
		return runDaemonStart(args[1:])
	case "stop":
		return runDaemonStop(args[1:])
	case "status":
		return runDaemonStatus(args[1:])
	case "statistics", "stats":
		return runDaemonStatistics(args[1:])
	case "repo":
		return runDaemonRepo(args[1:])
	case "jobs":
		return runDaemonJobs(args[1:])
	case "help", "-h", "--help":
		return printCommandHelp(os.Stdout, "daemon")
	default:
		return fmt.Errorf("unknown daemon command %q (want start, stop, status, statistics, repo, jobs)", args[0])
	}
}

// runDaemonRepo dispatches `got daemon repo ...` against the daemon the
// settings select: local IPC by default, the remote TLS endpoint when one is
// configured (§2). Remote `repo add` stays an administrator-only operation
// restricted to the configured source roots; the server enforces both.
func runDaemonRepo(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "usage: got daemon repo add|list|show|remove|rescan ...\n")
		return errors.New("no repo command given")
	}
	fs := newFlagSet("daemon repo")
	remote := registerRemoteClientFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(os.Stderr, "usage: got daemon repo add|list|show|remove|rescan ...\n")
		return errors.New("no repo command given")
	}
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return err
	}
	ctx := context.Background()
	c, err := dialDaemon(ctx, settings, remote)
	if err != nil {
		return fmt.Errorf("connect to daemon (is it running? `got daemon start`): %w", err)
	}
	defer func() { _ = c.Close() }()

	sub := rest[0]
	subArgs := rest[1:]
	switch sub {
	case "add":
		return runDaemonRepoAdd(ctx, c, subArgs)
	case "list":
		return runDaemonRepoList(ctx, c, subArgs)
	case "show":
		return runDaemonRepoShow(ctx, c, subArgs)
	case "remove":
		return runDaemonRepoRemove(ctx, c, subArgs)
	case "rescan":
		return runDaemonRepoRescan(ctx, c, subArgs)
	default:
		return fmt.Errorf("unknown repo command %q (want add, list, show, remove, rescan)", sub)
	}
}

func runDaemonRepoAdd(ctx context.Context, c *daemon.Client, args []string) error {
	fs := newFlagSet("daemon repo add")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: got daemon repo add PATH")
	}
	reply, err := c.AddRepository(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	if reply.GetCode() != daemon.CodeOK() {
		return fmt.Errorf("repo add: %s", reply.GetMessage())
	}
	rec := reply.GetRepository()
	health := "enabled"
	if rec.GetDegraded() {
		health = "degraded: " + rec.GetLastError()
	}
	fmt.Printf("registered %s (%s, %s): %s\n", rec.GetRepositoryId(), rec.GetKind(), health, rec.GetSource())
	return nil
}

func runDaemonRepoList(ctx context.Context, c *daemon.Client, args []string) error {
	fs := newFlagSet("daemon repo list")
	asJSON := fs.Bool("json", false, "print machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	reply, err := c.ListRepositories(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(reply.GetRepositories())
	}
	for _, rec := range reply.GetRepositories() {
		fmt.Printf("%s\t%s\t%s%s\n", rec.GetRepositoryId(), rec.GetKind(), rec.GetSource(), repoStateSuffix(rec))
	}
	return nil
}

// repoStateSuffix renders the degraded/disabled marker for one record.
func repoStateSuffix(rec *gotdv1.Repository) string {
	if rec.GetDegraded() {
		return " [degraded: " + rec.GetLastError() + "]"
	}
	if !rec.GetEnabled() {
		return " [disabled]"
	}
	return ""
}

func runDaemonRepoShow(ctx context.Context, c *daemon.Client, args []string) error {
	fs := newFlagSet("daemon repo show")
	asJSON := fs.Bool("json", false, "print machine-readable JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: got daemon repo show REPOSITORY")
	}
	rec, err := c.ShowRepository(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rec)
	}
	fmt.Printf("repository %s\n  uri:      %s\n  kind:     %s\n  source:   %s\n  enabled:  %t\n  degraded: %t\n",
		rec.GetRepositoryId(), rec.GetUri(), rec.GetKind(), rec.GetSource(), rec.GetEnabled(), rec.GetDegraded())
	if rec.GetLastError() != "" {
		fmt.Printf("  error:    %s\n", rec.GetLastError())
	}
	return nil
}

func runDaemonRepoRemove(ctx context.Context, c *daemon.Client, args []string) error {
	fs := newFlagSet("daemon repo remove")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: got daemon repo remove REPOSITORY")
	}
	reply, err := c.RemoveRepository(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	if reply.GetCode() != daemon.CodeOK() {
		return fmt.Errorf("repo remove: %s", reply.GetMessage())
	}
	fmt.Printf("unregistered %s (content on disk is untouched)\n", fs.Arg(0))
	return nil
}

func runDaemonRepoRescan(ctx context.Context, c *daemon.Client, args []string) error {
	fs := newFlagSet("daemon repo rescan")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id := ""
	if fs.NArg() == 1 {
		id = fs.Arg(0)
	} else if fs.NArg() > 1 {
		return errors.New("usage: got daemon repo rescan [REPOSITORY]")
	}
	reply, err := c.RescanRepository(ctx, id)
	if err != nil {
		return err
	}
	if reply.GetCode() != daemon.CodeOK() {
		return fmt.Errorf("repo rescan: %s", reply.GetMessage())
	}
	fmt.Println("rescan complete")
	return nil
}

// runDaemonStart starts or reuses the local daemon. Remote listener flags
// (§2/§6) configure this host's opt-in remote control plane: they are
// forwarded to the detached child on its command line, because the child's
// environment is deliberately sanitized of remote settings.
func runDaemonStart(args []string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("daemon start: %w", err)
		}
	}()
	fs := newFlagSet("daemon start")
	foreground := fs.Bool("foreground", false, "run in this terminal instead of detaching (service managers use this)")
	remote := registerRemoteServeFlags(fs)
	trackers := &trackerFlags{}
	trackers.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	logx.Infof("daemon start requested; foreground=%t", *foreground)
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return err
	}
	// start/stop always administer the host they execute on: an endpoint
	// selects a remote daemon for client commands, never a fork target.
	if settings.Endpoint != "" {
		return fmt.Errorf("GOT_DAEMON_ENDPOINT=%s names a remote daemon: `got daemon start` administers the local host, so unset the endpoint", settings.Endpoint)
	}
	cfg, wantsRemote, err := remote.serveConfig()
	if err != nil {
		return err
	}
	// Resolve before any fork: explicit input is fatal, while the default
	// list refreshes with cached/embedded fallback. The detached child uses
	// the fresh cache and the same forwarded flags.
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return err
	}
	selection, err := trackers.selection(context.Background(), cacheRoot)
	if err != nil {
		return err
	}
	if selection.Warning != nil {
		warnf("%v; using %s", selection.Warning, selection.Source)
	}
	trackerTiers := selection.Tiers
	if *foreground {
		return runDaemonForeground(settings, wantsRemote, cfg, trackerTiers, selection.Disabled)
	}
	// The detached child re-runs `daemon start --foreground` with these args;
	// the raw values ride the command line the way remote flags do. An
	// env-only configuration needs no forwarding: GOT_TRACKERS is not one of
	// the variables the child environment drops.
	child := append(remote.childArgs(), trackers.childArgs()...)
	result, err := daemon.StartDetached(settings.StateDir, 0, child...)
	if err != nil {
		return err
	}
	if result.AlreadyRunning {
		return reconcileRunningDaemon(settings.StateDir, wantsRemote, trackerTiers, selection.Disabled, result)
	}
	fmt.Printf("daemon started: pid %d, version %s, protocol %d, state %s\n",
		result.PID, result.Version, result.Protocol, settings.StateDir)
	return nil
}

// runDaemonForeground serves the daemon in this terminal, with whatever
// remote listener and tracker set the flags configured.
func runDaemonForeground(settings daemon.Settings, wantsRemote bool, cfg daemon.RemoteAccess,
	trackerTiers [][]string, noTrackers bool) error {
	opts := []daemon.ServeOption{}
	if wantsRemote {
		opts = append(opts, daemon.WithRemote(cfg))
	}
	if len(trackerTiers) > 0 {
		opts = append(opts, daemon.WithTrackers(trackerTiers))
	}
	if noTrackers {
		opts = append(opts, daemon.WithNoTrackers())
	}
	logx.Infof("daemon serving; version=%s state=%s (Ctrl+C drains and stops)", version.String(), settings.StateDir)
	return daemon.Serve(context.Background(), settings.StateDir, opts...)
}

// reconcileRunningDaemon answers a `daemon start` that found a daemon already
// running: the flags must agree with the process on disk, and the caller is
// told the daemon is up. A daemon already answering may carry different remote
// or tracker configuration: never silently accept flags the process ignores.
func reconcileRunningDaemon(stateDir string, wantsRemote bool, trackerTiers [][]string, noTrackers bool,
	result daemon.StartResult) error {
	if err := daemon.CheckRemoteConfigMatches(stateDir, wantsRemote); err != nil {
		return err
	}
	if err := daemon.CheckTrackersMatch(stateDir, trackerTiers, noTrackers); err != nil {
		return err
	}
	fmt.Printf("daemon already running: pid %d, version %s, protocol %d\n",
		result.PID, result.Version, result.Protocol)
	return nil
}

// runDaemonStop performs the graceful drain. It is idempotent: stopping an
// absent daemon succeeds.
func runDaemonStop(args []string) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("daemon stop: %w", err)
		}
	}()
	fs := newFlagSet("daemon stop")
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return err
	}
	if settings.Endpoint != "" {
		return fmt.Errorf("GOT_DAEMON_ENDPOINT=%s names a remote daemon: `got daemon stop` administers the local host, so unset the endpoint", settings.Endpoint)
	}
	if err := daemon.StopLocal(settings.StateDir, 10*time.Second); err != nil {
		return err
	}
	fmt.Println("daemon stopped")
	return nil
}

// daemonStatusJSON mirrors the `--json` status document.
type daemonStatusJSON struct {
	Running      bool     `json:"running"`
	PID          int      `json:"pid"`
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	Endpoint     string   `json:"endpoint"`
	Listen       string   `json:"listen"`
	UptimeSecs   int64    `json:"uptimeSeconds"`
	SwarmAddrs   []string `json:"swarmAddrs"`
	Trackers     []string `json:"trackers,omitempty"`
	NoTrackers   bool     `json:"noTrackers,omitempty"`
	StateDir     string   `json:"stateDir,omitempty"`
	LastKnownPID int      `json:"lastKnownPid,omitempty"`
	LastError    string   `json:"lastError,omitempty"`
}

// runDaemonStatus reports liveness without requiring a decision about it.
// With a remote endpoint it asks that daemon; otherwise it probes the local
// state root and reports its diagnostic PID file when nothing answers.
func runDaemonStatus(args []string) error {
	fs := newFlagSet("daemon status")
	asJSON := fs.Bool("json", false, "print machine-readable JSON")
	remote := registerRemoteClientFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return err
	}
	if settings.IsRemote() {
		return remoteDaemonStatus(context.Background(), settings, remote, *asJSON)
	}
	st := localDaemonStatus(settings.StateDir)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	printDaemonStatusText(settings.StateDir, st)
	return nil
}

// localDaemonStatus probes a local state root and reads its daemon.json: the
// tracker set is configuration persisted on disk, not an RPC, so it reports
// even while the daemon is down (§6). A down daemon leaves the diagnostic PID
// file the status text shows.
func localDaemonStatus(stateDir string) daemonStatusJSON {
	st := daemonStatusJSON{StateDir: stateDir}
	if cfg, cfgErr := daemon.LoadConfig(stateDir); cfgErr == nil {
		st.Trackers = flattenTrackerTiers(cfg.Trackers)
		st.NoTrackers = cfg.NoTrackers
	}
	health, err := daemon.Probe(stateDir)
	if err != nil {
		// Not running (or unhealthy): report the diagnostic PID file if any.
		if pid, perr := daemon.ReadPID(stateDir); perr == nil {
			st.LastKnownPID = pid
			st.LastError = "not running"
		} else {
			st.LastError = "not running (no state on disk)"
		}
		return st
	}
	st.Running = true
	st.PID = health.PID
	st.Version = health.Version
	st.Protocol = health.Protocol
	if health.Listen != "" {
		st.Listen = health.Listen
	} else {
		st.Listen = "local"
	}
	st.UptimeSecs = health.UptimeSeconds
	st.SwarmAddrs = health.SwarmAddrs
	return st
}

// printDaemonStatusText renders the human form of a local status.
func printDaemonStatusText(stateDir string, st daemonStatusJSON) {
	if !st.Running {
		fmt.Printf("daemon not running (state %s)\n", stateDir)
		return
	}
	fmt.Printf("daemon running: pid %d, version %s, protocol %d, uptime %ds\n",
		st.PID, st.Version, st.Protocol, st.UptimeSecs)
	if st.NoTrackers {
		fmt.Println("trackers: disabled")
	} else if len(st.Trackers) > 0 {
		fmt.Printf("trackers: %s\n", strings.Join(st.Trackers, ", "))
	}
	if st.Listen != "" && st.Listen != "local" {
		fmt.Printf("remote control: listening on %s\n", st.Listen)
	}
	if len(st.SwarmAddrs) > 0 {
		fmt.Printf("swarm: listening on %s\n", strings.Join(st.SwarmAddrs, ", "))
	}
}

// remoteDaemonStatus renders `got daemon status` against the endpoint the
// settings select. Errors name the endpoint, never the credential material.
func remoteDaemonStatus(ctx context.Context, settings daemon.Settings, remote remoteClientFlags, asJSON bool) error {
	c, err := dialDaemon(ctx, settings, remote)
	if err != nil {
		return fmt.Errorf("remote daemon at %s: %w", settings.Endpoint, err)
	}
	defer func() { _ = c.Close() }()
	st, err := c.Status(ctx)
	if err != nil {
		return fmt.Errorf("remote daemon at %s: %w", settings.Endpoint, err)
	}
	doc := daemonStatusJSON{
		Running:    st.GetRunning(),
		PID:        int(st.GetPid()),
		Version:    st.GetVersion(),
		Protocol:   int(daemon.ProtocolVersion),
		Endpoint:   settings.Endpoint,
		Listen:     st.GetListen(),
		UptimeSecs: st.GetUptimeSeconds(),
		SwarmAddrs: st.GetSwarmAddrs(),
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if !doc.Running {
		fmt.Printf("remote daemon at %s: not running\n", settings.Endpoint)
		return nil
	}
	fmt.Printf("remote daemon at %s: pid %d, version %s, protocol %d, uptime %ds\n",
		settings.Endpoint, doc.PID, doc.Version, doc.Protocol, doc.UptimeSecs)
	if doc.Listen != "" {
		fmt.Printf("listening on %s\n", doc.Listen)
	}
	if len(doc.SwarmAddrs) > 0 {
		fmt.Printf("swarm: listening on %s\n", strings.Join(doc.SwarmAddrs, ", "))
	}
	return nil
}

// runDaemonStatistics prints the counters and gauges.
func runDaemonStatistics(args []string) error {
	fs := newFlagSet("daemon statistics")
	asJSON := fs.Bool("json", false, "print machine-readable JSON")
	remote := registerRemoteClientFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return err
	}
	if settings.IsRemote() {
		return remoteDaemonStatistics(context.Background(), settings, remote, *asJSON)
	}
	stats, err := daemon.StatisticsLocal(settings.StateDir)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(stats)
	}
	fmt.Printf("verified downloaded %d B, uploaded %d B; repositories %d, torrents %d, peers %d, announces %d, tracker_announcing %d\n",
		stats.VerifiedBytesDownloaded, stats.VerifiedBytesUploaded,
		stats.Repositories, stats.Torrents, stats.ActivePeers, stats.Announces, stats.TrackerAnnouncing)
	return nil
}

// remoteDaemonStatistics renders the counters of the endpoint the settings
// select.
func remoteDaemonStatistics(ctx context.Context, settings daemon.Settings, remote remoteClientFlags, asJSON bool) error {
	c, err := dialDaemon(ctx, settings, remote)
	if err != nil {
		return fmt.Errorf("remote daemon at %s: %w", settings.Endpoint, err)
	}
	defer func() { _ = c.Close() }()
	raw, err := c.Statistics(ctx)
	if err != nil {
		return fmt.Errorf("remote daemon at %s: %w", settings.Endpoint, err)
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(raw)
	}
	fmt.Printf("remote daemon at %s: verified downloaded %d B, uploaded %d B; repositories %d, torrents %d, peers %d, announces %d, tracker_announcing %d\n",
		settings.Endpoint,
		raw.GetVerifiedBytesDownloaded(), raw.GetVerifiedBytesUploaded(),
		raw.GetRepositories(), raw.GetTorrents(), raw.GetActivePeers(), raw.GetAnnounces(), raw.GetTrackerAnnouncing())
	return nil
}
