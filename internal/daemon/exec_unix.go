// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// detachedSysProcAttr returns the unix process attributes for the detached
// daemon child: a new session detaches it from the starter's controlling
// terminal and process group, so the daemon survives the starter's exit and
// receives no terminal signals.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// parentDeathSignal ensures a daemon child that is killed as part of a process
// group teardown (for example Ctrl+C delivered to a shared terminal) does not
// die merely because its starter vanished; the daemon is meant to outlive its
// starter. Parent death is not signaled on unix, so this is a no-op here.
func parentDeathSignal() {}

// sanitizeEnv drops the daemon-client environment variables: the daemon
// process itself must never inherit the command's endpoint or bypass
// settings, or a client's remote endpoint could retarget a freshly started
// local daemon.
func sanitizeEnv() []string {
	return sanitizeEnvFrom(os.Environ())
}

// sanitizeEnvFrom filters a base environment, keeping everything except the
// daemon-client variables.
func sanitizeEnvFrom(base []string) []string {
	drop := map[string]bool{
		envDaemonMode:     true,
		envDaemonBypass:   true,
		envDaemonClient:   true,
		envDaemonState:    true,
		envRemoteListen:   true,
		envDaemonPassword: true,
		envRemoteCA:       true,
		envRemoteUser:     true,
	}
	var out []string
	for _, kv := range base {
		name, _, ok := cutEnv(kv)
		if !ok || drop[name] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// cutEnv splits NAME=VALUE.
func cutEnv(kv string) (name, value string, ok bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return "", "", false
}
