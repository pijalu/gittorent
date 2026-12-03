// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/source"
)

// pullFlags is the shared locator surface of `got pull`: an explicit locator wins,
// and with none the clone's own origin is used, which is the common case.
type pullFlags struct {
	repo      string
	loc       locators
	follow    bool
	merge     bool
	timeout   time.Duration
	discovery dhtFlags
	trackers  trackerFlags
	daemon    daemonFlags
}

// runPull brings an existing clone up to the newest published snapshot.
//
// This is the missing half of `got clone`: cloning into a directory that already
// holds a repository fails (canonical git refuses it too), so an update needs its
// own verb — and it has to work with no `git` binary on PATH, because a clone made
// by got must stay usable without one.
func runPull(args []string) error {
	fs := newFlagSet("pull")
	var opts pullFlags
	fs.StringVar(&opts.repo, "repo", ".", "path inside the working copy to update")
	opts.loc.register(fs)
	fs.BoolVar(&opts.follow, "follow", false,
		"follow the newest publication of the origin repository instead of the one it pins")
	fs.BoolVar(&opts.merge, "merge", false,
		"merge the snapshot into a diverged branch instead of refusing it (a merge commit the next publish distributes)")
	fs.DurationVar(&opts.timeout, "timeout", 0, "bound on discovery and transfer (default 5m)")
	opts.discovery.register(fs, false)
	opts.trackers.register(fs)
	opts.daemon.register(fs)
	if err := fs.Parse(flagsBeforeArgs(fs, args)); err != nil {
		return err
	}
	// The daemon policy validates before the update starts: a bypass with a
	// remote endpoint is a usage error, and a remote endpoint never pulls
	// through a local fork.
	daemonSettings, err := opts.daemon.settings()
	if err != nil {
		return err
	}
	if err := applyDiscoveryFlags(&opts.discovery); err != nil {
		return err
	}
	if err := opts.trackers.applyEnv(); err != nil {
		return fmt.Errorf("apply tracker flags: %w", err)
	}
	// The flag wins when given; otherwise GOT_FETCH_TIMEOUT names the bound,
	// so one variable covers both this command and the remote helper.
	if opts.timeout == 0 {
		opts.timeout = fetch.TimeoutFromEnv(0)
	}
	repo, err := gitlocal.Open(opts.repo)
	if err != nil {
		return err
	}
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return err
	}
	locator, err := pullLocator(repo, &opts)
	if err != nil {
		return err
	}
	locator = followLocator(locator, opts.follow)
	src, err := source.For(locator, cacheRoot, opts.timeout, warn)
	if err != nil {
		return err
	}
	defer fetch.CloseSource(src)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := fetch.Fetch(ctx, fetch.Options{
		CacheDir: cacheRoot,
		Source:   src,
		Peers:    pullPeers(&opts, locator),
		Timeout:  opts.timeout,
		Warn:     warn,
	})
	if err != nil {
		return err
	}
	defer result.Close()
	applied, err := applyMirror(ctx, result.MirrorDir, repo.Path(), opts.merge)
	if err != nil {
		return err
	}
	reportPull(applied)
	reportPinnedOrigin(applied, locator, result.Snapshot)
	// The pulled artifacts are verified cache content now: the daemon takes
	// over the persistent seeding the in-process peer cannot keep doing.
	registerWithDaemon(daemonSettings, cacheRoot, "pull")
	return nil
}

// followLocator applies the follow marker: a locator that pins one publication is
// asked for its repository's newest publication first, with the pin as fallback. An
// explicit --follow also covers a locator the user pasted, so nobody has to edit the
// clone's origin by hand to get updates.
func followLocator(locator string, follow bool) string {
	if !follow {
		// The marker may already be recorded in the origin URL, in which case it is
		// what the clone was created with and the resolver reads it there.
		return locator
	}
	return followOrigin(locator)
}

// pullPeers merges the peer hints a pull has: what the flags asked for, and what the
// origin locator carries. Reusing the origin's hints is what makes `got pull --id` work
// on a network where the name resolves to an address this machine cannot dial back — a
// router rarely lets a host reach its own external address — and nothing is deduplicated
// here because the fetch path normalizes the list.
func pullPeers(opts *pullFlags, locator string) []string {
	peers := append([]string(nil), opts.discovery.peerHints()...)
	return append(peers, source.PeersOf(locator)...)
}

// reportPinnedOrigin names the one thing a reader of "Already up to date" can get
// wrong. An origin that is a plain packed or magnet link pins one publication, so being
// up to date means "this publication", not "the newest one": following the repository
// is one flag away, and making that permanent is one line.
func reportPinnedOrigin(applied applyResult, locator string, snap *snapshot.Snapshot) {
	if !applied.UpToDate || snap == nil {
		return
	}
	target := strings.TrimPrefix(locator, source.Prefix)
	if strings.HasPrefix(target, source.FollowPrefix) {
		return
	}
	if !strings.HasPrefix(target, packed.Prefix) && !strings.HasPrefix(target, magnet.Scheme) {
		return
	}
	fmt.Printf("the origin pins sequence %d; to follow the newest publication run:\n"+
		"  got pull --follow\n"+
		"or make it permanent with:\n"+
		"  got remote set-url origin %s%s%s\n", snap.Sequence, source.Prefix, source.FollowPrefix, target)
}

// pullLocator resolves the locator to update from: an explicit flag when given,
// otherwise the origin URL the clone recorded, which is why `got pull` needs no
// arguments in a clone got created.
func pullLocator(repo *gitlocal.Repo, opts *pullFlags) (string, error) {
	if opts.loc.count() > 0 {
		return opts.loc.location()
	}
	remotes, err := repo.Remotes()
	if err != nil {
		return "", err
	}
	for _, remote := range remotes {
		if remote.Name != "origin" || len(remote.URLs) == 0 {
			continue
		}
		return remote.URLs[0], nil
	}
	return "", errors.New("this working copy has no origin to update from: " +
		"give --pointer, --magnet, --packed, --torrent or --id, or `got remote add origin got::<locator>`")
}

// reportPull prints what moved, in the same key-value shape the other got commands
// use, and says plainly when there was nothing to do.
func reportPull(applied applyResult) {
	if applied.UpToDate {
		fmt.Println("Already up to date.")
		return
	}
	fmt.Printf("from %s\n", shortCommit(applied.From))
	fmt.Printf("to %s\n", shortCommit(applied.To))
	fmt.Printf("ref %s\n", applied.Ref)
	if applied.Merged {
		fmt.Printf("merged as %s\n", shortCommit(applied.To))
		return
	}
	fmt.Printf("fast-forward %s..%s\n", shortCommit(applied.From), shortCommit(applied.To))
}

// shortCommit renders the first seven characters of a commit id, as the CLI does
// everywhere else it prints one.
func shortCommit(oid string) string {
	if len(oid) > 7 {
		return oid[:7]
	}
	return oid
}
