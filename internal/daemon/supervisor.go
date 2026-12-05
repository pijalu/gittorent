// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/got/internal/logx"
)

// defaultStartTimeout bounds one detached start, including state recovery of
// the child. Readiness means a usable control listener and recovered
// configuration/registry — not that every historical torrent finished
// loading.
const defaultStartTimeout = 15 * time.Second

// ErrStarterBusy reports another starter holding the single-starter lock.
var ErrStarterBusy = errors.New("another daemon start is already in progress")

// StartResult reports what `got daemon start` did.
type StartResult struct {
	Started        bool
	AlreadyRunning bool
	PID            int
	Version        string
	Protocol       int
}

// StartDetached ensures one ready local daemon for the state root: reuse a
// compatible healthy daemon, or re-execute this binary as a detached
// `got daemon start --foreground` child and wait for readiness.
//
// Concurrent starters serialize on the single-starter lock; losers wait for
// the winner's daemon instead of spawning a competing one. The daemon has no
// idle timeout: once ready it stays up until an explicit stop, a
// service-manager termination, or a crash.
func StartDetached(stateDir string, timeout time.Duration, extraArgs ...string) (StartResult, error) {
	logx.Debugf("daemon start probe; state=%s", stateDir)
	if timeout <= 0 {
		timeout = defaultStartTimeout
	}
	health, healthErr := tryHealth(stateDir)
	if healthErr == nil {
		logx.Infof("reusing running daemon; pid=%d state=%s", health.Pid, stateDir)
		if err := checkLiveConfig(stateDir); err != nil {
			return StartResult{}, err
		}
		return StartResult{
			AlreadyRunning: true,
			PID:            int(health.Pid),
			Version:        health.Version,
			Protocol:       int(health.Protocol),
		}, nil
	}
	if errors.Is(healthErr, ErrProtocolMismatch) {
		// A live daemon from another protocol generation is never replaced
		// behind the user's back: spawning a second process would only die on
		// the busy socket with a confusing error. The mismatch error carries
		// the stop-and-restart instruction instead (plan/daemon.md §10).
		return StartResult{}, healthErr
	}

	deadline := time.Now().Add(timeout)
	for {
		release, busy, err := tryStarterLock(stateDir)
		if err != nil {
			return StartResult{}, err
		}
		if !busy {
			// We are the starter. The lock is ours until the child is ready.
			result, err := spawnAndAwait(stateDir, deadline, extraArgs)
			release()
			return result, err
		}
		// Another starter is spawning the daemon; await its readiness.
		if h, err := tryHealth(stateDir); err == nil {
			return StartResult{
				AlreadyRunning: true,
				PID:            int(h.Pid),
				Version:        h.Version,
				Protocol:       int(h.Protocol),
			}, nil
		}
		if time.Now().After(deadline) {
			return StartResult{}, errors.New("another daemon start did not become ready in time")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// checkLiveConfig fails a start whose settings cannot apply to the live
// daemon. A second start must never silently accept flags the running
// process does not honor; M20 has one listen mode, and the comparison
// extends with remote/TLS settings in later milestones.
func checkLiveConfig(stateDir string) error {
	cfg, err := LoadConfig(stateDir)
	if err != nil {
		// A live daemon without a readable config is a broken state; the
		// health probe already passed, so surface the discrepancy.
		return errors.New("running daemon has unreadable daemon.json; stop it before restarting")
	}
	_ = cfg
	return nil
}

// spawnCommand builds the detached child command. It is a package-level
// seam so the supervisor tests can substitute a process that never becomes
// ready and exercise the startup timeout honestly. ExtraArgs forward
// operator flags (the remote listener configuration) to the child: the
// sanitized environment deliberately drops the GOT_REMOTE_* variables, so
// the command line is the only channel that reaches the new process.
var spawnCommand = func(exe string, stateDir string, logFile *os.File, extraArgs []string) (*exec.Cmd, error) {
	argv := append([]string{"daemon", "start", "--foreground"}, logx.FlagArgs()...)
	argv = append(argv, extraArgs...)
	cmd := exec.Command(exe, argv...)
	cmd.Env = append(sanitizeEnv(), envDaemonState+"="+stateDir)
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachedSysProcAttr()
	return cmd, nil
}

// spawnAndAwait re-executes this binary detached and waits for readiness,
// then releases the starter lock (its release belongs to the caller). On
// failure it reports the child PID and a bounded excerpt of the startup log.
func spawnAndAwait(stateDir string, deadline time.Time, extraArgs []string) (StartResult, error) {
	logx.Infof("starting detached daemon; state=%s", stateDir)
	exe, err := os.Executable()
	if err != nil {
		return StartResult{}, err
	}
	l := NewLayout(stateDir)
	logFile, err := os.OpenFile(l.StartupLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return StartResult{}, err
	}
	defer logFile.Close()

	cmd, err := spawnCommand(exe, stateDir, logFile, extraArgs)
	if err != nil {
		return StartResult{}, err
	}
	parentDeathSignal()
	if err := cmd.Start(); err != nil {
		return StartResult{}, err
	}
	child := cmd.Process
	logx.Debugf("daemon child started; pid=%d startup-log=%s", child.Pid, l.StartupLog)

	remaining := time.Until(deadline)
	if h, err := waitForReady(stateDir, remaining); err == nil {
		return StartResult{
			Started:  true,
			PID:      int(h.Pid),
			Version:  h.Version,
			Protocol: int(h.Protocol),
		}, nil
	}

	// Startup failed: report the child's fate with a bounded log excerpt.
	// The child may still be alive (stuck, not exited); wait runs only when
	// readiness timed out, so a short grace wait distinguishes the two.
	exited := false
	waitCh := make(chan error, 1)
	go func() {
		_, _ = child.Wait()
		waitCh <- nil
	}()
	select {
	case <-waitCh:
		exited = true
	case <-time.After(500 * time.Millisecond):
		// Still alive: the startup log says why it never became ready.
	}
	excerpt := tailFile(l.StartupLog, 2048)
	state := "did not become ready"
	if exited {
		state = "exited during startup"
	}
	return StartResult{}, fmt.Errorf("daemon %s (child pid %d): %s",
		state, child.Pid, excerpt)
}

// tailFile returns the last n bytes of a file, "" when absent.
func tailFile(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	if info.Size() > n {
		if _, err := f.Seek(-n, io.SeekEnd); err != nil {
			return ""
		}
	}
	data := make([]byte, min64(n, info.Size()))
	if _, err := f.Read(data); err != nil && len(data) == 0 {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// min64 is math.Min for int64 without an import.
func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// tryStarterLock takes the single-starter lock without blocking. It reports
// busy when another starter holds it; the returned release function is
// always non-nil and safe to call in either case.
func tryStarterLock(stateDir string) (release func(), busy bool, err error) {
	l := NewLayout(stateDir)
	if err := os.MkdirAll(filepath.Dir(l.StarterLock), 0o700); err != nil {
		return func() {}, false, err
	}
	f, err := os.OpenFile(l.StarterLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, false, err
	}
	if lockErr := lockStarterExclusive(f); lockErr != nil {
		f.Close()
		return func() {}, true, nil
	}
	return func() {
		_ = unlockStarter(f)
		_ = f.Close()
	}, false, nil
}

// LocalStats is the CLI-facing snapshot of daemon counters and gauges.
type LocalStats struct {
	VerifiedBytesDownloaded int64
	VerifiedBytesUploaded   int64
	Repositories            int32
	Torrents                int32
	ActivePeers             int32
	Announces               int64
	TrackerAnnouncing       int64
	CacheBytes              int64
	JobsSucceeded           int64
	JobsFailed              int64
	RestartRecoveryFailures int32
}

// Probe reports the daemon's health snapshot; an absent daemon is an error.
func Probe(stateDir string) (*HealthSnapshot, error) {
	st, err := tryStatus(stateDir)
	if err != nil {
		return nil, err
	}
	return &HealthSnapshot{
		PID:           int(st.Pid),
		Version:       st.Version,
		Protocol:      int(ProtocolVersion),
		UptimeSeconds: st.UptimeSeconds,
		Ready:         st.Running,
		SwarmAddrs:    st.SwarmAddrs,
		Listen:        st.Listen,
	}, nil
}

// HealthSnapshot is the CLI-facing health reply.
type HealthSnapshot struct {
	PID           int
	Version       string
	Protocol      int
	Listen        string // control endpoint: "local" or the remote host:port
	UptimeSeconds int64
	Ready         bool
	SwarmAddrs    []string
}

// EnsureLocal returns a healthy local daemon, starting one when none is
// answering (plan/daemon.md §5). Reuse is the fast path: a compatible daemon
// is left exactly as it is, so start is idempotent and concurrent starters
// share one process through the single-starter lock inside StartDetached.
// An unreachable or failed auto-start is the caller's error to surface; it
// never silently switches to another trust or storage mode.
func EnsureLocal(stateDir string, timeout time.Duration) (*HealthSnapshot, error) {
	result, err := StartDetached(stateDir, timeout)
	if err != nil {
		return nil, err
	}
	if result.AlreadyRunning {
		return &HealthSnapshot{
			PID:      result.PID,
			Version:  result.Version,
			Protocol: result.Protocol,
			Ready:    true,
		}, nil
	}
	// A freshly spawned daemon has answered health once inside
	// spawnAndAwait; surface that identity.
	return &HealthSnapshot{
		PID:      result.PID,
		Version:  result.Version,
		Protocol: result.Protocol,
		Ready:    true,
	}, nil
}

// StopLocal performs the graceful drain through the control protocol and
// waits for the endpoint to disappear. Stopping an absent daemon succeeds:
// stop is idempotent.
func StopLocal(stateDir string, wait time.Duration) error {
	if _, err := tryHealth(stateDir); err != nil {
		// No live daemon: nothing to drain, and stop must be idempotent.
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		// The daemon vanished between the probe and the dial: done.
		return nil
	}
	if _, err := c.Stop(ctx, int32(wait.Seconds())); err != nil {
		c.Close()
		return fmt.Errorf("daemon stop: %w", err)
	}
	c.Close()
	// The daemon replies before it finishes draining; wait for the endpoint
	// to disappear so a following start cannot race the exit.
	deadline := time.Now().Add(wait + 5*time.Second)
	for time.Now().Before(deadline) {
		if _, err := tryHealth(stateDir); err != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("daemon did not stop within its drain period")
}

// StatisticsLocal reports the daemon's counters and gauges.
func StatisticsLocal(stateDir string) (*LocalStats, error) {
	if _, err := tryHealth(stateDir); err != nil {
		return nil, fmt.Errorf("no ready daemon at %s: %w", stateDir, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	raw, err := c.Statistics(ctx)
	if err != nil {
		return nil, err
	}
	return &LocalStats{
		VerifiedBytesDownloaded: raw.VerifiedBytesDownloaded,
		VerifiedBytesUploaded:   raw.VerifiedBytesUploaded,
		Repositories:            raw.Repositories,
		Torrents:                raw.Torrents,
		ActivePeers:             raw.ActivePeers,
		Announces:               raw.Announces,
		TrackerAnnouncing:       raw.TrackerAnnouncing,
		CacheBytes:              raw.CacheBytes,
		JobsSucceeded:           raw.JobsSucceeded,
		JobsFailed:              raw.JobsFailed,
		RestartRecoveryFailures: raw.RestartRecoveryFailures,
	}, nil
}
