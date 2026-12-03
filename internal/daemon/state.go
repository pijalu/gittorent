// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/pointer"
)

// FormatVersion is the on-disk schema version of daemon.json and
// registry.json. Loaders refuse newer or older formats instead of guessing.
const FormatVersion = 1

// ProtocolVersion is the control-protocol version clients and servers must
// agree on before any mutating RPC runs. It is carried by daemon.json and by
// every protobuf request.
const ProtocolVersion = 1

// dialTimeout bounds every local health probe and IPC dial.
const dialTimeout = 2 * time.Second

var (
	// ErrNoState reports a missing state file (never a running daemon).
	ErrNoState = errors.New("no daemon state on disk")
	// ErrBadState reports unreadable, corrupt, or unsupported daemon state.
	ErrBadState = errors.New("invalid daemon state")
)

// Layout names every path the daemon owns under one state root. All of it is
// per-user state; nothing here is a repository path.
type Layout struct {
	Root     string
	Config   string // daemon.json: non-secret configuration and format version
	Registry string // registry.json: repositories and durable source records
	Socket   string // local IPC endpoint (unix socket or named pipe name)
	PID      string // daemon.pid: diagnostic, never the sole liveness proof
	Log      string // daemon.jsonl: bounded structured operational log
	// StartupLog captures stdout/stderr of a detached start until readiness.
	StartupLog string
	Counters   string // counters.json: cumulative verified byte counters across restarts
	// Transactions holds one JSON record per in-flight or recently finished
	// receive-pack push (§12.3): phase, expected/proposed refs, and the
	// candidate's signed snapshot identity. Recovery reconciles from these.
	Transactions string
	RemoteCache  string // remote/cache: server-local persistent download cache
	RemoteTLS    string // remote/tls: server key/certificate when file-backed
	StarterLock  string // starter.lock: single-starter mutex
}

// NewLayout derives the state layout from one root.
func NewLayout(root string) Layout {
	return Layout{
		Root:         root,
		Config:       filepath.Join(root, "daemon.json"),
		Registry:     filepath.Join(root, "registry.json"),
		Socket:       socketPath(root),
		PID:          filepath.Join(root, "daemon.pid"),
		Log:          filepath.Join(root, "daemon.jsonl"),
		StartupLog:   filepath.Join(root, "daemon-startup.log"),
		Counters:     filepath.Join(root, "counters.json"),
		Transactions: filepath.Join(root, "transactions"),
		RemoteCache:  filepath.Join(root, "remote", "cache"),
		RemoteTLS:    filepath.Join(root, "remote", "tls"),
		StarterLock:  filepath.Join(root, "starter.lock"),
	}
}

// Config is the daemon.json content: non-secret configuration plus a format
// version. Secrets never enter this file; remote credentials live in their
// own operator-provisioned store.
type Config struct {
	Format   int    `json:"format"`
	Protocol int    `json:"protocol"`
	Version  string `json:"version"` // got build version of the running daemon
	// Listen is the control endpoint the daemon currently serves: "local" or
	// "host:port" for an explicitly enabled remote listener.
	Listen string `json:"listen"`
	// StartedAt is a unix timestamp used for status uptime reporting.
	StartedAt int64 `json:"startedAt"`
	PID       int   `json:"pid"`
	// DownloadJobs bounds simultaneous repository jobs.
	DownloadJobs int  `json:"downloadJobs"`
	SeedLimit    int  `json:"seedLimit"`
	RemoteOn     bool `json:"remoteOn"`
	// Trackers are the announce URL tiers (BEP 12) the operator set at start
	// (--tracker); they apply to every torrent the daemon mounts. Plain JSON
	// like the rest of this file, so an operator can read what is in force.
	Trackers   [][]string `json:"trackers,omitempty"`
	NoTrackers bool       `json:"noTrackers,omitempty"`
}

// PrepareState creates the state layout with user-only permissions. On unix
// the user-only root is also what makes the socket private; on Windows the
// profile directory already scopes it.
func PrepareState(root string) (Layout, error) {
	l := NewLayout(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return l, fmt.Errorf("create daemon state dir: %w", err)
	}
	// Repair permissions on a pre-existing directory; a world-readable state
	// root would expose the registry and hand out the socket name.
	if fi, err := os.Stat(root); err == nil {
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			if err := os.Chmod(root, 0o700); err != nil {
				return l, fmt.Errorf("restrict daemon state dir: %w", err)
			}
		}
	}
	for _, dir := range []string{filepath.Dir(l.Log), l.RemoteCache, l.RemoteTLS} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return l, fmt.Errorf("create daemon state dir %s: %w", dir, err)
		}
	}
	return l, nil
}

// SaveConfig writes daemon.json atomically: a crash mid-write leaves the
// previous complete file, never a partial one.
func SaveConfig(root string, cfg *Config) error {
	l := NewLayout(root)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsx.WriteFileAtomic(l.Config, data, 0o600)
}

// LoadConfig reads daemon.json and refuses formats it cannot interpret. A
// missing file is ErrNoState; unreadable or version-mismatched content is
// ErrBadState — both tell the caller a daemon never got this far.
func LoadConfig(root string) (Config, error) {
	l := NewLayout(root)
	data, err := os.ReadFile(l.Config)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("%s: %w", l.Config, ErrNoState)
	}
	if err != nil {
		return Config{}, err
	}
	if len(data) > maxConfigBytes {
		return Config{}, fmt.Errorf("%s: %w (%d bytes)", l.Config, ErrBadState, len(data))
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("%s: %w: %v", l.Config, ErrBadState, err)
	}
	if cfg.Format != FormatVersion {
		return Config{}, fmt.Errorf("%s: format %d, want %d: %w", l.Config, cfg.Format, FormatVersion, ErrBadState)
	}
	return cfg, nil
}

// maxConfigBytes bounds daemon.json reads.
const maxConfigBytes = 1 << 20

// WritePID records the running daemon's PID. The PID file is diagnostic:
// liveness is proven by answering the health RPC, never by a file's presence.
func WritePID(root string, pid int) error {
	l := NewLayout(root)
	return fsx.WriteFileAtomic(l.PID, []byte(fmt.Sprintf("%d\n", pid)), 0o600)
}

// ReadPID returns the recorded PID or ErrNoState when absent/garbage.
func ReadPID(root string) (int, error) {
	l := NewLayout(root)
	data, err := os.ReadFile(l.PID)
	if errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("%s: %w", l.PID, ErrNoState)
	}
	if err != nil {
		return 0, err
	}
	var pid int
	if _, err := fmt.Sscanf(string(data), "%d", &pid); err != nil {
		return 0, fmt.Errorf("%s: %w", l.PID, ErrBadState)
	}
	return pid, nil
}

// ClearPID removes the PID file. Removing an absent file is fine: stop must
// be idempotent.
func ClearPID(root string) error {
	err := os.Remove(NewLayout(root).PID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// CheckRemoteConfigMatches refuses a `got daemon start` whose remote
// configuration disagrees with the daemon already answering (plan/daemon.md
// §10): a second start must never silently accept flags the running process
// does not honor. An absent daemon state matches any request.
func CheckRemoteConfigMatches(root string, wantsRemote bool) error {
	cfg, err := LoadConfig(root)
	if errors.Is(err, ErrNoState) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read running daemon configuration: %w", err)
	}
	if cfg.RemoteOn != wantsRemote {
		want := "local-only"
		if wantsRemote {
			want = "with remote access"
		}
		have := "local-only"
		if cfg.RemoteOn {
			have = "with remote access"
		}
		return fmt.Errorf(
			"running daemon was started %s but this start requests %s; stop it with 'got daemon stop' and start it again",
			have, want)
	}
	return nil
}

// CheckTrackersMatch refuses a `got daemon start` whose tracker set
// disagrees with the daemon already answering: trackers are process-wide
// configuration (plan/tracker.md §3), and a second start must never leave
// the operator announcing to a set they did not request — the same
// never-silently-accept rule CheckRemoteConfigMatches applies to the remote
// plane. An absent daemon state matches any request.
func CheckTrackersMatch(root string, tiers [][]string, disabled bool) error {
	cfg, err := LoadConfig(root)
	if errors.Is(err, ErrNoState) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read running daemon configuration: %w", err)
	}
	want := pointer.TrackerTiers(tiers)
	if cfg.NoTrackers == disabled && trackerTiersEqual(want, cfg.Trackers) {
		return nil
	}
	return fmt.Errorf(
		"running daemon uses %s but this start requests %s; stop it with 'got daemon stop' and start it again",
		describeTrackerConfig(cfg.Trackers, cfg.NoTrackers), describeTrackerConfig(want, disabled))
}

// trackerTiersEqual compares two tier sets element-wise (order matters: the
// first tier is the one announce tries first).
func trackerTiersEqual(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for j := range a[i] {
			if a[i][j] != b[i][j] {
				return false
			}
		}
	}
	return true
}

func describeTrackerConfig(tiers [][]string, disabled bool) string {
	if disabled {
		return "trackers disabled"
	}
	return describeTrackerTiers(tiers)
}

// describeTrackerTiers renders a tier set for a refusal message: "no
// trackers" or the flat URL list.
func describeTrackerTiers(tiers [][]string) string {
	if len(tiers) == 0 {
		return "no trackers"
	}
	var urls []string
	for _, tier := range tiers {
		urls = append(urls, tier...)
	}
	return strings.Join(urls, ", ")
}
