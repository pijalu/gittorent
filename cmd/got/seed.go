// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/seed"
	"github.com/pijalu/gittorent/internal/swarm"
)

// uploadReport is how often a serving command reports what it has actually sent.
// The numbers are per info-hash payload bytes, which is the only honest evidence
// that a node contributed rather than merely existed.
const uploadReport = 2 * time.Second

// uploads is the per-torrent counter a serving node reports. Both a publisher's
// seeder and a cache server satisfy it.
type uploads interface {
	Hashes() []string
	Uploaded(infoHash string) int64
}

// runSeedCache serves everything a client cache holds: the chunks it downloaded
// and the snapshot documents it resolved, announced to the DHT (plan.md §9.6).
// It is what turns "I cloned it" into "I can serve it".
func runSeedCache(args []string) error {
	fs := newFlagSet("seed")
	cache := fs.String("cache", "", "cache root to serve (default GOT_CACHE or the XDG cache)")
	listen := fs.String("listen", ":0", "torrent listen address (empty host accepts every interface)")
	var limits limitFlags
	limits.register(fs)
	var flags dhtFlags
	flags.register(fs, true)
	var trackers trackerFlags
	trackers.register(fs)
	// seed stays the explicit foreground seeder during the daemon migration
	// (plan/daemon.md §8), so its daemon flags validate the policy — a
	// forbidden combination is a usage error — without registering anything:
	// seed serves exactly the cache it was given, in this process.
	var daemonPolicy daemonFlags
	daemonPolicy.register(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := daemonPolicy.settings(); err != nil {
		return err
	}
	caps, err := limits.resolve()
	if err != nil {
		return err
	}
	cacheRoot, err := cacheOr(*cache)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	node, err := announceNode(ctx, &flags)
	if err != nil {
		return err
	}
	if node != nil {
		defer func() { _ = node.Close() }()
	}
	trackerTiers, noTrackers, err := trackers.announceTiers(ctx, cacheRoot, flags.announcing())
	if err != nil {
		return err
	}
	server, err := seed.Serve(ctx, seed.Options{
		CacheRoot:  cacheRoot,
		ListenAddr: *listen,
		Announce:   announceTarget(node, flags.announcing()),
		Trackers:   trackerTiers,
		NoTrackers: noTrackers,
		NoAnnounce: !flags.announcing(),
		Limits:     caps,
		Warn:       warn,
	})
	if err != nil {
		return err
	}
	defer server.Close()
	if err := seed.Check(server); err != nil {
		return fmt.Errorf("%w in %s: clone or resolve something first, or point --cache at a warm cache",
			err, cacheRoot)
	}
	fmt.Printf("cache %s\ntorrents %d\n", cacheRoot, len(server.Hashes()))
	fmt.Printf("seeders %v\n", server.Addrs())
	if !caps.Unlimited() {
		fmt.Printf("limits %s\n", caps)
	}
	for _, hash := range sortedHashes(server.Hashes()) {
		fmt.Printf("torrent %s\n", hash)
	}
	fmt.Println("serving; press ctrl-c to stop")
	watchUploads(ctx, []uploads{server})
	<-ctx.Done()
	return nil
}

// announceNode starts the DHT node a serving command advertises through, or
// returns nil when discovery is off: serving without announcing is legal, so it
// is a mode, not an error.
func announceNode(ctx context.Context, flags *dhtFlags) (*dhtx.Node, error) {
	if flags.offline || dhtx.Off() {
		warn("serving without announcing: discovery is off")
		return nil, nil
	}
	cfg, err := flags.options().Config()
	if err != nil {
		return nil, err
	}
	node, err := dhtx.New(cfg)
	if err != nil {
		return nil, err
	}
	_ = ctx
	return node, nil
}

// announceTarget adapts a node to the announce interface, and returns nil when
// the user asked not to advertise: serving without announcing is legal, the node
// is simply not findable (§9.3).
func announceTarget(node *dhtx.Node, announce bool) swarm.Announcer {
	if node == nil || !announce {
		return nil
	}
	return node
}

// watchUploads prints a line per torrent whose upload counter grew, and returns
// when ctx ends. A serving command that reports nothing looks identical to one
// that is broken, so this is how a peer shows its work.
func watchUploads(ctx context.Context, nodes []uploads) {
	ticker := time.NewTicker(uploadReport)
	defer ticker.Stop()
	seen := make(map[string]int64)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, node := range nodes {
				reportUploads(node, seen)
			}
		}
	}
}

// reportUploads prints the counters that changed since the last report.
func reportUploads(node uploads, seen map[string]int64) {
	for _, hash := range node.Hashes() {
		total := node.Uploaded(hash)
		if total <= seen[hash] {
			continue
		}
		seen[hash] = total
		fmt.Printf("upload %s %d\n", hash, total)
	}
}

// sortedHashes lists info-hashes deterministically.
func sortedHashes(hashes []string) []string {
	out := append([]string(nil), hashes...)
	sort.Strings(out)
	return out
}

// cacheOr resolves the cache root a command should use.
func cacheOr(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	cacheRoot, err := fetch.DefaultCacheRoot()
	if err != nil {
		return "", err
	}
	if cacheRoot == "" {
		return "", errors.New("no cache directory: set GOT_CACHE")
	}
	return cacheRoot, nil
}
