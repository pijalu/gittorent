// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// This file owns automatic registration (plan/daemon.md §3): successful got
// init, clone, pull, and publish register their repository with the daemon
// when daemon mode is enabled. init registers only — it never signs or
// publishes an ordinary Git repository. Under --no-daemon the hook is a
// no-op: it neither starts, contacts, nor depends on a daemon.

package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// RegisterAfterCommand registers one source path with the local daemon after
// a successful got command. It resolves the daemon policy from the
// environment (a Git remote helper has no ordinary CLI argument channel),
// reuses or starts the local daemon, and reports failures to the caller —
// which warns instead of failing the finished operation, because the CLI
// must not claim a repository is seeding when registration failed.
//
// Under a disabled or remote policy it does nothing: a remote endpoint
// selects remote-state administration, never an automatic local fork.
func RegisterAfterCommand(path string, warn func(string)) error {
	settings, err := Resolve(Options{})
	if err != nil {
		return err
	}
	return RegisterAfterCommandSettings(settings, path, warn)
}

// RegisterAfterCommandSettings is RegisterAfterCommand with the policy the
// command's own daemon flags resolved to: an explicit flag outranks the
// environment the no-argument variant reads. The same rules apply — a bypass
// or remote policy registers nothing, and failures are reported, not fatal.
//
// The path is resolved on the client side, here: the daemon may have been
// started from any directory (it survives the command that started it), so a
// relative spelling such as init's default "." would otherwise resolve
// against the daemon's working directory and register — or refuse — the
// wrong place.
func RegisterAfterCommandSettings(settings Settings, path string, warn func(string)) error {
	if !settings.UseDaemon || settings.IsRemote() {
		return nil
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if err := ensureRegistered(settings.StateDir, path); err != nil {
		if warn != nil {
			warn(err.Error())
		}
		return err
	}
	return nil
}

// ensureRegistered makes the local daemon know path: reuse or start it, then
// add the record. Start is idempotent, so concurrent registering commands
// share one daemon.
func ensureRegistered(stateDir, path string) error {
	if _, err := EnsureLocal(stateDir, 0); err != nil {
		return fmt.Errorf("start daemon for registration: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return fmt.Errorf("connect to daemon for registration: %w", err)
	}
	defer func() { _ = c.Close() }()
	reply, err := c.AddRepository(ctx, path)
	if err != nil {
		return fmt.Errorf("register %s: %w", path, err)
	}
	if reply.GetCode() != CodeOK() {
		return fmt.Errorf("register %s: %s", path, reply.GetMessage())
	}
	return nil
}
