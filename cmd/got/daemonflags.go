// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"strings"

	"github.com/pijalu/gittorent/internal/daemon"
)

// daemonFlags is the daemon policy surface plan/daemon.md §8 gives every
// transfer/publication command plus registration-only init: --daemon,
// --no-daemon, --daemon-endpoint, and --daemon-state-dir. An empty string
// means "unset", so the environment variable and the documented default
// apply — a flag always wins over its variable, repository-wide convention.
//
// The flags resolve through daemon.Resolve, which rejects the combinations
// the control plane forbids (a bypass with a remote endpoint, a remote
// policy without an endpoint) before the command does any work.
type daemonFlags struct {
	mode     string // --daemon / GOT_DAEMON
	noDaemon bool   // --no-daemon / GOT_NO_DAEMON=1
	endpoint string // --daemon-endpoint / GOT_DAEMON_ENDPOINT
	stateDir string // --daemon-state-dir / GOT_DAEMON_STATE_DIR
}

// register adds the daemon policy flags to one command's flag set.
func (f *daemonFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.mode, "daemon", "", "daemon policy: auto, off, local, or remote (default \"auto\", or GOT_DAEMON)")
	fs.BoolVar(&f.noDaemon, "no-daemon", false,
		"run direct, without starting or contacting a daemon (or GOT_NO_DAEMON=1)")
	fs.StringVar(&f.endpoint, "daemon-endpoint", "",
		"explicit remote daemon host:port (or GOT_DAEMON_ENDPOINT)")
	fs.StringVar(&f.stateDir, "daemon-state-dir", "",
		"daemon state root to use or start (default the per-user state, or GOT_DAEMON_STATE_DIR)")
}

// settings resolves the flags against the environment with the documented
// precedence, ready for the daemon client library.
func (f *daemonFlags) settings() (daemon.Settings, error) {
	return daemon.Resolve(f.options())
}

func (f *daemonFlags) options() daemon.Options {
	return daemon.Options{
		Mode:     daemon.Policy(f.mode),
		Endpoint: f.endpoint,
		StateDir: f.stateDir,
		NoDaemon: f.noDaemon,
	}
}

// explicit reports whether any daemon flag was given on the command line.
// Only then does the child helper's environment need managing at all: an
// inherited GOT_NO_DAEMON=1 is the helper contract's normal input.
func (f *daemonFlags) explicit() bool {
	return f.mode != "" || f.noDaemon || f.endpoint != "" || f.stateDir != ""
}

// helperEnv returns the daemon policy entries git-remote-got must see beyond
// what it inherits (plan/daemon.md §8). The helper is a child process, so its
// settings travel in its environment — and an explicit flag has to beat the
// shell's exported variable, which is why the caller first strips the
// inherited policy variables and these entries replace them.
// Credential and trust settings (GOT_DAEMON_PASSWORD, future TLS material)
// have no command-line flag by design; they reach the helper by inheritance
// alone.
func (f *daemonFlags) helperEnv() []string {
	if !f.explicit() {
		return nil
	}
	env := make([]string, 0, 4)
	if f.mode != "" {
		env = append(env, daemon.EnvDaemon+"="+f.mode)
	}
	if f.noDaemon {
		env = append(env, daemon.EnvNoDaemon+"=1")
	}
	if f.endpoint != "" {
		env = append(env, daemon.EnvEndpoint+"="+f.endpoint)
	}
	if f.stateDir != "" {
		env = append(env, daemon.EnvStateDir+"="+f.stateDir)
	}
	return env
}

// daemonPolicyEnvVars are exactly the variables an explicit daemon flag
// overrides in a child environment. GOT_NO_DAEMON and GOT_DAEMON_ENDPOINT are
// the git-remote-got compatibility surfaces; stripping only these keeps any
// credential or trust variable the operator exported.
var daemonPolicyEnvVars = []string{daemon.EnvDaemon, daemon.EnvNoDaemon, daemon.EnvEndpoint, daemon.EnvStateDir}

// applyDaemonFlagsToEnv rewrites a child process environment so the daemon
// policy the command line chose is what the child sees: the inherited policy
// variables are dropped and the explicit flags appended in their place. A
// command line without daemon flags returns env unchanged, because the
// inherited variables are the documented channel for helper invocations.
func applyDaemonFlagsToEnv(env []string, f *daemonFlags) []string {
	if f == nil || !f.explicit() {
		return env
	}
	kept := env[:0:0]
	for _, entry := range env {
		dropped := false
		for _, name := range daemonPolicyEnvVars {
			if strings.HasPrefix(entry, name+"=") {
				dropped = true
				break
			}
		}
		if !dropped {
			kept = append(kept, entry)
		}
	}
	return append(kept, f.helperEnv()...)
}
