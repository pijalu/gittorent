// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pijalu/gittorent/internal/daemon"
	"golang.org/x/term"
)

// remoteServeFlags carries the `got daemon start` flags that opt this host
// into the remote control plane (plan/daemon.md §2, §6). Remote access is
// disabled by default and never has defaults: every artifact is explicit.
type remoteServeFlags struct {
	listen    *string
	cert      *string
	key       *string
	basic     *string
	roots     *string
	publicAny *bool
}

func registerRemoteServeFlags(fs *flag.FlagSet) remoteServeFlags {
	f := remoteServeFlags{
		listen:    fs.String("remote-listen", "", "opt-in remote control listener, host:port (requires the other remote flags)"),
		cert:      fs.String("remote-tls-cert", "", "TLS server certificate PEM for the remote listener"),
		key:       fs.String("remote-tls-key", "", "TLS server private key PEM for the remote listener"),
		basic:     fs.String("remote-basic-file", "", "operator-provisioned Basic credential database (JSON)"),
		roots:     fs.String("remote-source-roots", "", string(filepath.ListSeparator)+"-separated directories remote `repo add` may register"),
		publicAny: fs.Bool("remote-public", false, "confirm a wildcard remote bind (0.0.0.0 or [::]) exposed beyond loopback"),
	}
	return f
}

// requested reports whether any remote flag was provided at all.
func (f remoteServeFlags) requested() bool {
	return *f.listen != "" || *f.cert != "" || *f.key != "" || *f.basic != "" || *f.roots != ""
}

// serveConfig validates the flags into a daemon.RemoteAccess. A wildcard
// bind without --remote-public is prohibited (§6): the refusal names the
// confirmation flag instead of binding anything.
func (f remoteServeFlags) serveConfig() (daemon.RemoteAccess, bool, error) {
	if !f.requested() {
		return daemon.RemoteAccess{}, false, nil
	}
	cfg := daemon.RemoteAccess{
		ListenAddr: *f.listen,
		TLSCert:    *f.cert,
		TLSKey:     *f.key,
		BasicFile:  *f.basic,
	}
	if *f.roots != "" {
		cfg.SourceRoots = filepath.SplitList(*f.roots)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, true, err
	}
	if cfg.IsWildcardBind() && !*f.publicAny {
		return cfg, true, fmt.Errorf(
			"remote listen address %q binds beyond loopback; repeat the command with --remote-public to confirm the wider exposure",
			*f.listen)
	}
	return cfg, true, nil
}

// childArgs renders the flags for the detached child's command line: the
// child environment is sanitized of remote settings, so the argv is the only
// channel that carries the operator's remote configuration forward.
func (f remoteServeFlags) childArgs() []string {
	if !f.requested() {
		return nil
	}
	args := []string{}
	if *f.listen != "" {
		args = append(args, "--remote-listen", *f.listen)
	}
	if *f.cert != "" {
		args = append(args, "--remote-tls-cert", *f.cert)
	}
	if *f.key != "" {
		args = append(args, "--remote-tls-key", *f.key)
	}
	if *f.basic != "" {
		args = append(args, "--remote-basic-file", *f.basic)
	}
	if *f.roots != "" {
		args = append(args, "--remote-source-roots", *f.roots)
	}
	if *f.publicAny {
		args = append(args, "--remote-public")
	}
	return args
}

// remoteClientFlags carries the client-side trust and identity inputs for
// talking to a remote daemon (§6/§8): the pinned CA, the Basic user, and a
// password that arrives only through the documented channels (environment
// for automation, or an echo-free terminal prompt). A password flag is
// prohibited by spec.
type remoteClientFlags struct {
	caFile *string
	user   *string
}

func registerRemoteClientFlags(fs *flag.FlagSet) remoteClientFlags {
	return remoteClientFlags{
		caFile: fs.String("remote-ca-file", "", "CA PEM used to authenticate the remote daemon (default $GOT_REMOTE_CA, else system roots)"),
		user:   fs.String("remote-basic-user", "", "Basic auth user for the remote daemon (default $GOT_REMOTE_USER)"),
	}
}

// isStdinTerminal reports whether the password prompt can run (tests
// substitute it to exercise the prompt path).
var isStdinTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// remoteTarget resolves the flags and environment into a dialable target,
// prompting for the password without echo when stdin is a terminal.
func (f remoteClientFlags) remoteTarget(settings daemon.Settings) (daemon.RemoteTarget, error) {
	ca := envOrDefault(daemon.EnvRemoteCA, *f.caFile)
	user := envOrDefault(daemon.EnvRemoteUser, *f.user)
	target := daemon.RemoteTarget{Addr: settings.Endpoint, CACert: ca, User: user}
	password := os.Getenv(daemon.EnvPassword)
	if password == "" {
		if isStdinTerminal() {
			entered, err := readPasswordPrompt("Remote daemon password for " + user + ": ")
			if err != nil {
				return target, fmt.Errorf("read remote password: %w", err)
			}
			password = entered
		} else {
			return target, fmt.Errorf(
				"remote daemon %s needs credentials: set GOT_DAEMON_PASSWORD (automation) or run from a terminal to be prompted",
				settings.Endpoint)
		}
	}
	target.Password = password
	return target, nil
}

// envOrDefault prefers the flag value and falls back to the environment.
func envOrDefault(envName, flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	return os.Getenv(envName)
}

// readPasswordPrompt is the echo-free prompt seam (tests substitute it).
var readPasswordPrompt = func(prompt string) (string, error) {
	// The prompt goes to stderr: stdout stays a machine-readable stream, and
	// term.ReadPassword reads one line from the terminal with echo off.
	fmt.Fprint(os.Stderr, prompt)
	entered, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(entered), nil
}

// dialDaemon resolves the daemon endpoint for one client command: remote
// when the settings name an endpoint, local IPC otherwise.
func dialDaemon(ctx context.Context, settings daemon.Settings, remote remoteClientFlags) (*daemon.Client, error) {
	if !settings.IsRemote() {
		return daemon.DialLocal(ctx, settings.StateDir)
	}
	target, err := remote.remoteTarget(settings)
	if err != nil {
		return nil, err
	}
	c, err := daemon.DialRemote(ctx, target)
	if err != nil {
		return nil, err
	}
	return c, nil
}
