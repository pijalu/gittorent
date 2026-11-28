// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/source"
)

// pullFlags is the shared locator surface of `got pull`: an explicit locator wins,
// and with none the clone's own origin is used, which is the common case.
type pullFlags struct {
	repo      string
	pointer   string
	magnet    string
	repoID    string
	timeout   time.Duration
	discovery dhtFlags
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
	fs.StringVar(&opts.pointer, "pointer", "", "pointer file to update from (default: the origin URL)")
	fs.StringVar(&opts.magnet, "magnet", "", "magnet link to update from")
	fs.StringVar(&opts.repoID, "id", "", "repository id to resolve through the DHT")
	fs.DurationVar(&opts.timeout, "timeout", 0, "bound on discovery and transfer (default 5m)")
	opts.discovery.register(fs, false)
	if err := fs.Parse(flagsBeforeArgs(fs, args)); err != nil {
		return err
	}
	if err := applyDiscoveryFlags(&opts.discovery); err != nil {
		return err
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
		Timeout:  opts.timeout,
		Warn:     warn,
	})
	if err != nil {
		return err
	}
	defer result.Close()
	applied, err := applyMirror(ctx, result.MirrorDir, repo.Path())
	if err != nil {
		return err
	}
	reportPull(applied)
	return nil
}

// pullLocator resolves the locator to update from: an explicit flag when given,
// otherwise the origin URL the clone recorded, which is why `got pull` needs no
// arguments in a clone got created.
func pullLocator(repo *gitlocal.Repo, opts *pullFlags) (string, error) {
	if opts.pointer != "" || opts.magnet != "" || opts.repoID != "" {
		return locationFor(opts.pointer, opts.magnet, opts.repoID)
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
		"give --pointer, --magnet or --id, or `got remote add origin got::<locator>`")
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
