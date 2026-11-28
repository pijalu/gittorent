// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/publish"
)

// Republication intervals from plan.md §9.3: items expire after about two
// hours, so a live publisher refreshes them well inside that window and
// re-announces torrents more often than the item.
const (
	itemRepublishInterval = 45 * time.Minute
	announceInterval      = 30 * time.Minute
	publishTimeout        = 20 * time.Second
)

// dhtFlags are the discovery settings every command shares.
type dhtFlags struct {
	bootstrap string
	offline   bool
	announce  bool
}

// register adds the flags. `announce` is only meaningful where torrents are
// seeded, so callers that cannot announce leave it out.
func (f *dhtFlags) register(fs *flag.FlagSet, withAnnounce bool) {
	fs.StringVar(&f.bootstrap, "bootstrap", "", "comma-separated DHT nodes to start from (default: the public routers)")
	fs.BoolVar(&f.offline, "offline", false, "forbid network discovery; use only hints and the cache")
	if withAnnounce {
		fs.BoolVar(&f.announce, "announce", true, "announce the seeded torrents to the DHT")
	}
}

// options turns the flags into discovery settings.
func (f *dhtFlags) options() dhtx.Options {
	var bootstrap []string
	for _, addr := range strings.Split(f.bootstrap, ",") {
		if addr = strings.TrimSpace(addr); addr != "" {
			bootstrap = append(bootstrap, addr)
		}
	}
	return dhtx.Options{Bootstrap: bootstrap, Offline: f.offline}
}

// dhtSource builds a resolver from an explicit repository ID.
func dhtSource(repoID string, flags *dhtFlags, timeout time.Duration) (*dhtx.Resolver, error) {
	if _, err := identity.ParseRepoID(repoID); err != nil {
		return nil, err
	}
	if dhtx.Off() {
		return nil, fmt.Errorf("%w: GOT_DHT is off; set GOT_DHT=on, or clone from a magnet link or pointer file", dhtx.ErrDiscoveryOff)
	}
	cacheRoot, err := defaultCacheRoot()
	if err != nil {
		return nil, err
	}
	cfg, err := flags.options().Config()
	if err != nil {
		return nil, err
	}
	resolver, err := dhtx.NewResolverWith(cfg, cacheRoot, repoID, timeout)
	if err != nil {
		return nil, err
	}
	resolver.Warn = warn
	return resolver, nil
}

// startDiscovery publishes the mutable item and announces the seeded torrents.
// Failure to reach a DHT node is reported and tolerated: publishing must work
// with no network at all, so discovery is an addition, never a prerequisite.
func startDiscovery(ctx context.Context, result *publish.Result, repoPath string, flags *dhtFlags) (func(), error) {
	if flags.offline {
		return func() {}, nil
	}
	cfg, err := flags.options().Config()
	if err != nil {
		return nil, err
	}
	gitDir, err := gitDirFor(repoPath)
	if err != nil {
		return nil, err
	}
	key, err := publish.LoadKey(gitDir)
	if err != nil {
		return nil, err
	}
	node, err := dhtx.New(cfg)
	if err != nil {
		return nil, err
	}
	port, err := seederPort(result)
	if err != nil {
		_ = node.Close()
		return nil, err
	}
	publisher := &discovery{
		node:     node,
		key:      key,
		result:   result,
		port:     port,
		announce: flags.announce,
	}
	publisher.publishItem(ctx)
	publisher.announceAll()
	go publisher.refreshLoop(ctx)
	return func() {
		publisher.stopAnnounces()
		_ = node.Close()
	}, nil
}

// discovery keeps one publication reachable: the item refreshed and the
// torrents announced for as long as `got serve` runs.
type discovery struct {
	node     *dhtx.Node
	key      *identity.Key
	result   *publish.Result
	port     int
	announce bool
	stops    []func()
}

// publishItem puts the signed mutable item and reports, but does not fail on,
// an unreachable DHT.
func (d *discovery) publishItem(ctx context.Context) {
	item := dhtx.Item{Sequence: d.result.Sequence, InfoHash: d.result.SnapshotArtifact.InfoHash}
	putCtx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := d.node.Put(putCtx, d.key, item); err != nil {
		warnf("dht item not published: %v", err)
	}
}

// announceAll advertises every seeded info-hash, snapshot first.
func (d *discovery) announceAll() {
	if !d.announce {
		return
	}
	hashes := append([]string{d.result.SnapshotArtifact.InfoHash}, chunkHashes(d.result)...)
	for _, hash := range hashes {
		stop, err := d.node.Announce(hash, d.port)
		if err != nil {
			warnf("dht announce %s: %v", hash, err)
			continue
		}
		d.stops = append(d.stops, stop)
	}
}

// refreshLoop keeps the item fresh and the announces alive until ctx ends.
// Republication is idempotent: same sequence, same signature inputs, so a
// restarted publisher converges instead of rewriting history (§9.3).
func (d *discovery) refreshLoop(ctx context.Context) {
	itemTick := time.NewTicker(itemRepublishInterval)
	defer itemTick.Stop()
	announceTick := time.NewTicker(announceInterval)
	defer announceTick.Stop()
	for {
		select {
		case <-ctx.Done():
			d.stopAnnounces()
			return
		case <-itemTick.C:
			d.publishItem(ctx)
		case <-announceTick.C:
			d.stopAnnounces()
			d.announceAll()
		}
	}
}

func (d *discovery) stopAnnounces() {
	for _, stop := range d.stops {
		stop()
	}
	d.stops = nil
}

// seederPort is the dialable torrent port the DHT announces carry.
func seederPort(result *publish.Result) (int, error) {
	addrs := result.Seeder.Addrs()
	if len(addrs) == 0 {
		return 0, fmt.Errorf("seeder is not listening on any address")
	}
	_, port, err := net.SplitHostPort(addrs[0])
	if err != nil {
		return 0, fmt.Errorf("parse seeder address %q: %w", addrs[0], err)
	}
	value, err := strconv.Atoi(port)
	if err != nil {
		return 0, fmt.Errorf("parse seeder port %q: %w", port, err)
	}
	return value, nil
}

// chunkHashes lists every artifact info-hash of a publication.
func chunkHashes(result *publish.Result) []string {
	hashes := make([]string, 0, len(result.Chunks))
	for _, chunk := range result.Chunks {
		hashes = append(hashes, chunk.InfoHash)
	}
	return hashes
}

// gitDirFor resolves the git directory of a working tree path.
func gitDirFor(repoPath string) (string, error) {
	runner, err := gitx.New(context.Background())
	if err != nil {
		return "", err
	}
	opened, err := runner.Open(context.Background(), repoPath)
	if err != nil {
		return "", err
	}
	return opened.GitDir, nil
}

// defaultCacheRoot resolves the client cache root.
func defaultCacheRoot() (string, error) {
	return fetch.DefaultCacheRoot()
}

// warn writes one degraded-discovery line to stderr; Git protocol traffic owns
// stdout, so a warning must never go there.
func warn(line string) {
	fmt.Fprintf(os.Stderr, "got: %s\n", line)
}

func warnf(format string, args ...any) {
	warn(fmt.Sprintf(format, args...))
}
