// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/pijalu/got/internal/cache"
	"github.com/pijalu/got/internal/daemon"
	"github.com/pijalu/got/internal/fetch"
)

// runCache implements `got cache info` and `got cache prune`.
//
// A cache only grows by design: every verified snapshot and every chunk pack behind it stays
// so the clone keeps working offline and the rollback guard keeps its evidence. That is the
// right default and the wrong end state, because a subscriber to an active repository ends up
// holding every publication it ever saw. These two commands are the bound: look at what is
// there, then drop what no retained snapshot references.
func runCache(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("got cache: give a subcommand: info or prune")
	}
	switch args[0] {
	case "info":
		return runCacheInfo(args[1:])
	case "prune":
		return runCachePrune(args[1:])
	default:
		return fmt.Errorf("got cache: unknown subcommand %q, use info or prune", args[0])
	}
}

// runCacheInfo prints where the cache is and what fills it.
func runCacheInfo(args []string) error {
	fs := newFlagSet("cache info")
	root := fs.String("cache", "", "cache root to inspect (default: GOT_CACHE, else the user cache)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cacheRoot, err := cacheRootOr(*root)
	if err != nil {
		return err
	}
	info, err := cache.Describe(cacheRoot)
	if err != nil {
		return err
	}
	fmt.Printf("cache %s\n", info.Root)
	fmt.Printf("chunks %d packs %d bytes\n", info.ChunkPacks, info.ChunkBytes)
	var repoBytes int64
	for _, repo := range info.Repositories {
		repoBytes += repo.Bytes
	}
	fmt.Printf("repositories %d total %d bytes\n", len(info.Repositories), repoBytes+info.ChunkBytes)
	for _, repo := range info.Repositories {
		fmt.Printf("repository %s\n", repo.ID)
		fmt.Printf("  sequence %d\n", repo.Highest)
		fmt.Printf("  snapshots %d %s\n", len(repo.Snapshots), sequencesOf(repo.Snapshots))
		fmt.Printf("  bytes %d\n", repo.Bytes)
	}
	return nil
}

// runCachePrune drops superseded snapshots and unreferenced chunk packs.
func runCachePrune(args []string) error {
	fs := newFlagSet("cache prune")
	root := fs.String("cache", "", "cache root to prune (default: GOT_CACHE, else the user cache)")
	keep := fs.Int("keep", 2, "snapshots to keep per repository, newest first")
	dryRun := fs.Bool("dry-run", false, "report what would be removed and change nothing")
	var daemonPolicy daemonFlags
	daemonPolicy.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := daemonPolicy.settings()
	if err != nil {
		return err
	}
	cacheRoot, err := cacheRootOr(*root)
	if err != nil {
		return err
	}
	result, err := pruneWithDaemonPolicy(settings, cacheRoot, *keep, *dryRun)
	if err != nil {
		return err
	}
	verb := "removed"
	if *dryRun {
		verb = "would remove"
	}
	for _, removal := range result.Removals {
		fmt.Printf("%s %s (%d bytes): %s\n", verb, removal.Path, removal.Bytes, removal.Reason)
	}
	fmt.Printf("%s %d files %d bytes\n", verb, len(result.Removals), result.Bytes)
	for id, kept := range result.Kept {
		fmt.Printf("kept %s sequences %v\n", id, kept)
	}
	return nil
}

// pruneWithDaemonPolicy mediates a live local daemon's seeds before deleting
// anything. An absent daemon keeps the historical direct path; once a daemon
// answers, every RPC failure is fatal — never a fallback to an unsafe direct
// prune. Explicit --no-daemon/off never probes or contacts the daemon.
func pruneWithDaemonPolicy(settings daemon.Settings, cacheRoot string, keep int, dryRun bool) (cache.PruneResult, error) {
	if !settings.UseDaemon {
		return cache.Prune(cacheRoot, keep, dryRun)
	}
	if settings.IsRemote() {
		return cache.PruneResult{}, fmt.Errorf("cache prune is a local operation; unset the remote daemon endpoint and retry")
	}
	result, err := daemon.PruneCacheWithLocal(context.Background(), settings.StateDir, cacheRoot, keep, dryRun)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("daemon cache prune: %w", err)
	}
	return result, nil
}

// sequencesOf renders a snapshot list compactly.
func sequencesOf(files []cache.SnapshotFile) string {
	if len(files) == 0 {
		return "none"
	}
	out := ""
	for i, file := range files {
		if i > 0 {
			out += ","
		}
		out += strconv.FormatInt(file.Sequence, 10)
	}
	return out
}

// cacheRootOr resolves the cache root a command runs against.
func cacheRootOr(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	root, err := fetch.DefaultCacheRoot()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(root); err != nil {
		return "", fmt.Errorf("no cache at %s yet: clone or pull something first, or pass --cache", root)
	}
	return root, nil
}
