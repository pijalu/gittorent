// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// Policy selects how ordinary got commands relate to a daemon.
type Policy string

const (
	// PolicyAuto starts or reuses a local daemon when a command can use one.
	PolicyAuto Policy = "auto"
	// PolicyOff bypasses daemon use and auto-start entirely.
	PolicyOff Policy = "off"
	// PolicyLocal forces the local daemon path (endpoint stays local IPC).
	PolicyLocal Policy = "local"
	// PolicyRemote forces remote-state administration (endpoint must be set).
	PolicyRemote Policy = "remote"
)

// Environment variables that configure daemon behavior. GOT_NO_DAEMON and
// GOT_DAEMON_ENDPOINT are compatibility surfaces for git-remote-got.
const (
	EnvDaemon    = "GOT_DAEMON"
	EnvNoDaemon  = "GOT_NO_DAEMON"
	EnvEndpoint  = "GOT_DAEMON_ENDPOINT"
	EnvStateDir  = "GOT_DAEMON_STATE_DIR"
	EnvRemListen = "GOT_REMOTE_LISTEN"
	// EnvRemoteCA pins the CA the client uses to authenticate a remote
	// daemon; EnvRemoteUser carries the default --remote-basic-user.
	EnvRemoteCA   = "GOT_REMOTE_CA"
	EnvRemoteUser = "GOT_REMOTE_USER"
	// EnvPassword carries the remote Basic password for automation. Documented
	// as visible to process/service inspection; interactive input is preferred.
	EnvPassword = "GOT_DAEMON_PASSWORD"
)

// Internal aliases for the build-tagged exec files, which drop exactly these
// names from the detached child's environment.
const (
	envDaemonMode     = EnvDaemon
	envDaemonBypass   = EnvNoDaemon
	envDaemonClient   = EnvEndpoint
	envDaemonState    = EnvStateDir
	envRemoteListen   = EnvRemListen
	envDaemonPassword = EnvPassword
	envRemoteCA       = EnvRemoteCA
	envRemoteUser     = EnvRemoteUser
)

var (
	// ErrBadPolicy reports an unrecognized daemon policy value.
	ErrBadPolicy = errors.New("invalid daemon policy (want auto, off, local, or remote)")
	// ErrBadEndpoint reports an endpoint that is neither local IPC nor host:port.
	ErrBadEndpoint = errors.New("invalid daemon endpoint (want empty for local IPC, or host:port)")
	// ErrRemoteNoDaemon reports the forbidden remote endpoint + bypass pair.
	ErrRemoteNoDaemon = errors.New("--no-daemon cannot be combined with a remote daemon endpoint; unset GOT_DAEMON_ENDPOINT to run a local direct operation")
	// ErrRemoteNeedsEndpoint reports remote policy without an endpoint.
	ErrRemoteNeedsEndpoint = errors.New("remote daemon policy needs an endpoint; set GOT_DAEMON_ENDPOINT to host:port")
)

// Options carries explicit flag-level overrides. Empty string means unset so
// the environment and defaults can apply, matching the repository-wide
// convention that a flag always wins over its environment variable. The
// bypass likewise: EnvNoDaemon applies only when no explicit policy flag
// names a mode, and an explicit --no-daemon outranks an exported policy.
type Options struct {
	Mode     Policy // --daemon / GOT_DAEMON
	Endpoint string // --daemon-endpoint / GOT_DAEMON_ENDPOINT
	StateDir string // --daemon-state-dir / GOT_DAEMON_STATE_DIR
	// NoDaemon mirrors --no-daemon; EnvNoDaemon applies when false.
	NoDaemon bool
}

// Settings is the resolved daemon configuration for one command.
type Settings struct {
	Mode     Policy
	Endpoint string // "" selects local IPC; host:port selects a remote daemon
	StateDir string
	NoDaemon bool
	// UseDaemon reports whether the command should talk to (or start) a daemon.
	UseDaemon bool
	// Remote reports whether the endpoint addresses a remote daemon host.
	Remote bool
}

// IsRemote reports whether the settings address a remote daemon endpoint.
func (s Settings) IsRemote() bool { return s.Endpoint != "" }

// Resolve applies the precedence explicit flag, environment variable, default
// and validates the combination. Precedence note: the `got config` layer does
// not exist yet, so resolution ends at the documented default until a user
// configuration file is introduced.
func Resolve(opts Options) (Settings, error) {
	// The bypass applies from the environment only when the command line
	// chose no policy at all: an explicit --daemon flag outranks an exported
	// GOT_NO_DAEMON=1, and an explicit --no-daemon outranks an exported
	// GOT_DAEMON (plan/daemon.md §7). Credentials have no flag by design, so
	// their variables always travel untouched.
	noDaemon := opts.NoDaemon
	if opts.Mode == "" && !opts.NoDaemon {
		noDaemon = envBool(EnvNoDaemon)
	}
	mode := resolveMode(opts.Mode)
	if opts.Mode == "" && opts.NoDaemon {
		mode = PolicyAuto
	}
	endpoint := resolveEnv(opts.Endpoint, EnvEndpoint)
	stateDir := resolveEnv(opts.StateDir, EnvStateDir)

	if endpoint != "" {
		if err := validateEndpoint(endpoint); err != nil {
			return Settings{}, err
		}
	}
	if noDaemon && endpoint != "" {
		return Settings{}, ErrRemoteNoDaemon
	}
	if err := checkMode(mode, endpoint); err != nil {
		return Settings{}, err
	}
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	return Settings{
		Mode:      mode,
		Endpoint:  endpoint,
		StateDir:  stateDir,
		NoDaemon:  noDaemon,
		Remote:    endpoint != "",
		UseDaemon: mode != PolicyOff && !noDaemon,
	}, nil
}

// resolveMode applies the flag-over-environment-over-default precedence to
// the policy value.
func resolveMode(flagValue Policy) Policy {
	if flagValue != "" {
		return flagValue
	}
	if env := Policy(os.Getenv(EnvDaemon)); env != "" {
		return env
	}
	return PolicyAuto
}

// resolveEnv applies the flag-over-environment precedence to one string
// setting.
func resolveEnv(flagValue, env string) string {
	if flagValue != "" {
		return flagValue
	}
	return os.Getenv(env)
}

// checkMode validates the policy value and the combinations the control
// plane forbids.
func checkMode(mode Policy, endpoint string) error {
	switch mode {
	case "", PolicyAuto, PolicyOff, PolicyLocal, PolicyRemote:
	default:
		return fmt.Errorf("%w: got %q", ErrBadPolicy, mode)
	}
	if mode == PolicyRemote && endpoint == "" {
		return ErrRemoteNeedsEndpoint
	}
	return nil
}

// validateEndpoint accepts host:port with a numeric nonzero port, and nothing
// else. Schemes, paths, and bare hosts are refused so a typo never silently
// selects remote-state administration.
func validateEndpoint(endpoint string) error {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" || port == "" {
		return fmt.Errorf("%w: got %q", ErrBadEndpoint, endpoint)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%w: bad port in %q", ErrBadEndpoint, endpoint)
	}
	return nil
}

// envBool reports whether v is set to a truthy value (1, true, yes, on).
func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// RemoteEndpointRequest reports the remote endpoint the environment selects
// for this process, and whether the --no-daemon bypass was requested beside
// it. The Git remote helper consumes it to refuse remote-state
// administration: its ordinary fetch needs the shared local verified mirror,
// so a remote endpoint is the operator's configuration error to fix
// (plan/daemon.md §7).
func RemoteEndpointRequest() (endpoint string, bypassed bool) {
	return os.Getenv(EnvEndpoint), envBool(EnvNoDaemon)
}
