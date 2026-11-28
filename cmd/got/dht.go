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
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/swarm"
)

// itemRepublishInterval is how often a live publisher refreshes its mutable item.
// BEP-44 items expire after about two hours, so 45 minutes leaves room for one
// missed round (plan.md §9.3). Torrent announces share swarm.AnnounceInterval so
// one constant and one doc sentence define the cadence.
const (
	itemRepublishInterval = 45 * time.Minute
	publishTimeout        = 20 * time.Second
)

// dhtFlags are the discovery settings every command shares.
type dhtFlags struct {
	bootstrap  string
	peers      string
	offline    bool
	announce   bool
	noAnnounce bool
}

// register adds the flags. `announce` is only meaningful where torrents are
// seeded, so callers that cannot announce leave it out.
func (f *dhtFlags) register(fs *flag.FlagSet, withAnnounce bool) {
	fs.StringVar(&f.bootstrap, "bootstrap", "", "comma-separated DHT nodes to start from (default: the public routers)")
	fs.StringVar(&f.peers, "peer", "", "comma-separated peer addresses to dial directly (no discovery needed)")
	fs.BoolVar(&f.offline, "offline", false, "forbid network discovery; use only hints and the cache")
	if withAnnounce {
		fs.BoolVar(&f.announce, "announce", true, "announce the seeded torrents to the DHT")
		// The usage text has always spelled the off switch --no-announce, so it
		// has to exist: --announce=false alone reads like a typo to a user who
		// copied the documented form.
		fs.BoolVar(&f.noAnnounce, "no-announce", false, "seed without announcing, the same as --announce=false")
	}
}

// announcing reports whether the seeded torrents should be announced. Both
// spellings of the off switch win over the default.
func (f dhtFlags) announcing() bool { return f.announce && !f.noAnnounce }

// options turns the flags into discovery settings.
func (f *dhtFlags) options() dhtx.Options {
	return dhtx.Options{Bootstrap: swarm.SplitList(f.bootstrap), Offline: f.offline}
}

// peerHints are the explicit addresses the flags ask for, comma separated.
func (f *dhtFlags) peerHints() []string { return swarm.SplitList(f.peers) }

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
	resolver.Peers = flags.peerHints()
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
	d := &discovery{
		node:      node,
		key:       key,
		item:      dhtx.Item{Sequence: result.Sequence, InfoHash: result.SnapshotArtifact.InfoHash},
		port:      port,
		hashes:    publishedHashes(result),
		announces: swarm.NewAnnounces(node, swarm.AnnounceInterval, warn),
	}
	// The item is the publication's name, so it is published and refreshed either
	// way; only the torrent announces are optional (§9.3 "not announcing is
	// legal").
	d.publishItem(ctx)
	go d.republishLoop(ctx)
	if flags.announcing() {
		d.announces.Hold(d.hashes, d.port)
		go d.announces.Run(ctx)
	}
	return func() {
		d.announces.Stop()
		_ = node.Close()
	}, nil
}

// discovery keeps one publication reachable: the item refreshed, and every
// torrent it seeds announced on the shared cadence.
type discovery struct {
	node      *dhtx.Node
	key       *identity.Key
	item      dhtx.Item
	port      int
	hashes    []string
	announces *swarm.Announces
}

// publishItem puts the signed mutable item and reports, but does not fail on,
// an unreachable DHT. A failure here costs freshness, never correctness.
func (d *discovery) publishItem(ctx context.Context) {
	putCtx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := d.node.Put(putCtx, d.key, d.item); err != nil {
		warnf("dht item not published: %v", err)
	}
}

// republishLoop keeps the item fresh until ctx ends. Republication is idempotent:
// same sequence, same signature inputs, so a restarted publisher converges
// instead of rewriting history (§9.3).
func (d *discovery) republishLoop(ctx context.Context) {
	ticker := time.NewTicker(itemRepublishInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.publishItem(ctx)
		}
	}
}

// publishedHashes lists every torrent a publication serves: its chunks, then the
// snapshot document that names them.
func publishedHashes(result *publish.Result) []string {
	hashes := make([]string, 0, len(result.Chunks)+1)
	hashes = append(hashes, result.SnapshotArtifact.InfoHash)
	return append(hashes, chunkHashes(result)...)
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
	runner, err := gitengine.Open(context.Background())
	if err != nil {
		return "", err
	}
	opened, err := runner.Open(context.Background(), repoPath)
	if err != nil {
		return "", err
	}
	return opened.GitDir(), nil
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
