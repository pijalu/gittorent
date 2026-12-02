// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/pijalu/gittorent/internal/daemon"
	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/swarm"
)

// cloneWithoutGit is `got clone` on a machine that has no git: the verified bare
// mirror is fetched into the cache as usual, and the working copy is created from
// that mirror by the local backend instead of by `git clone`. Same artifacts, same
// verification order, no subprocess.
//
// The clone's `origin` is rewritten to the `got::` location, so a later `git
// fetch` (on a machine that does have git) uses the remote helper rather than a
// stale path into the cache.
func cloneWithoutGit(location, target, cacheRoot string, flags *dhtFlags, daemonSettings daemon.Settings) error {
	if err := applyDiscoveryFlags(flags); err != nil {
		return err
	}
	source, err := resolverForLocation(location, flags, 0)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer fetch.CloseSource(source)
	fmt.Printf("Cloning into '%s'...\n", target)
	result, err := fetch.Fetch(ctx, fetch.Options{CacheDir: cacheRoot, Source: source})
	if err != nil {
		return err
	}
	defer result.Close()
	repo, err := gitlocal.Clone(result.MirrorDir, target, gitlocal.CloneOptions{})
	if err != nil {
		return err
	}
	if err := repo.RemoveRemote("origin"); err != nil {
		return err
	}
	// Record the follow marker, not just the pin: the clone is the publication that
	// was shared, and later fetches follow the repository (see recordFollowOrigin).
	location = followOrigin(location)
	if err := repo.AddRemote("origin", "got::"+location); err != nil {
		return err
	}
	ref, commit, err := repo.Head()
	if err != nil {
		return err
	}
	fmt.Printf("sequence %d\nchecked out %s at %s\nremote origin %s\n", result.Sequence, ref, commit, "got::"+location)
	// The clone's verified artifacts seed persistently from the daemon.
	registerWithDaemon(daemonSettings, cacheRoot, "clone")
	return nil
}

// applyDiscoveryFlags turns the parsed discovery flags into the environment the
// fetch path reads, which is what the helper route does for its child process.
// The flags win, so the caller's intent is not overridden by the shell.
func applyDiscoveryFlags(flags *dhtFlags) error {
	if flags.offline {
		if err := os.Setenv(dhtx.EnvDHT, "off"); err != nil {
			return fmt.Errorf("disable discovery: %w", err)
		}
	} else if flags.bootstrap != "" {
		if err := os.Setenv(dhtx.EnvBootstrap, flags.bootstrap); err != nil {
			return fmt.Errorf("set dht bootstrap: %w", err)
		}
	}
	if hints := flags.peerHints(); len(hints) > 0 {
		if err := os.Setenv(swarm.EnvPeers, strings.Join(hints, ",")); err != nil {
			return fmt.Errorf("set peer hints: %w", err)
		}
	}
	return nil
}
