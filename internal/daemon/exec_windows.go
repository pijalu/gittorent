// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package daemon

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// detachedSysProcAttr returns the Windows process attributes for the detached
// daemon child: a new process group keeps it out of the starter's Ctrl+C
// group, and DETACHED_PROCESS removes any inherited console, so the daemon
// has no window and no terminal to receive signals through.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
}

// parentDeathSignal is unix-only; Windows has no equivalent and needs none.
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
