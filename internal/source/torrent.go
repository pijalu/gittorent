// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source

import (
	"context"
	"fmt"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/torrentfile"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

// This file is the one place that knows how a magnet-path locator becomes a
// resolver. Three locator forms run the magnet path — a magnet link, a packed
// link, and a `.torrent` document — and every caller (`source.For` here, the
// CLI's resolverForLocation there) goes through these constructors, so a
// locator means the same thing everywhere and the two routers cannot drift.
//
// The rule they implement is #32's resolution: a locator that carries peer
// hints is complete in itself and dials exactly those, as before; a locator
// that names its swarm by info-hash alone is usable wherever the DHT is, and
// refused loudly — with the remedy — wherever it is not. Availability is never
// invented at parse time: the refusal is the configuration error it is, because
// the user asked for discovery to be off.

// MagnetFor builds the resolver for a magnet link.
func MagnetFor(uri, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	inner, err := magnet.NewSource(uri, cacheRoot, timeout)
	if err != nil {
		return nil, err
	}
	inner.Warn = warn
	return withSwarm(inner, inner, inner.Link.Peers, warn)
}

// PackedFor builds the resolver for a packed link, which expands to the magnet
// path: same hints, same BEP-9 exchange, same verification.
func PackedFor(uri, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	inner, err := packed.NewSource(uri, cacheRoot, timeout)
	if err != nil {
		return nil, err
	}
	inner.Source.Warn = warn
	return withSwarm(inner, inner.Source, inner.Source.Link.Peers, warn)
}

// TorrentFileFor builds the resolver for a `.torrent` document. The file's own
// metainfo travels with the source, so no metadata exchange is needed — but the
// bytes still need somebody to serve them, which is what the swarm half is for.
func TorrentFileFor(path, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	inner, err := torrentfile.NewSource(path, cacheRoot, timeout)
	if err != nil {
		return nil, err
	}
	inner.Source.Warn = warn
	return withSwarm(inner, inner.Source, inner.Source.Link.Peers, warn)
}

// withSwarm attaches the DHT to a magnet-path source whose locator names no
// peers, and refuses the combination nobody can act on: no hints and no
// discovery. A hinted locator is left exactly as it was — the hints are the
// whole network definition its publisher chose, and a link that names its peers
// must not start dialing DHT routers the publisher never mentioned.
//
// outer is the resolver as the locator form shapes it (a packed link keeps its
// packed String, a torrent file its expanded link); inner is the magnet source
// underneath it, the one the swarm attaches to.
func withSwarm(outer fetch.Source, inner *magnet.Source, hints []string, warn func(string)) (fetch.Source, error) {
	if len(hints) > 0 {
		return outer, nil
	}
	if dhtx.Off() {
		disabled, err := trackerlist.Disabled()
		if err != nil {
			return nil, err
		}
		if !disabled {
			// A tr-only link, or the default list for a trackerless link, is a
			// complete discovery source. Resolve validates and mounts it.
			return outer, nil
		}
		return nil, fmt.Errorf("%w: the locator names no peers and discovery is off, with trackers disabled too: "+
			"set GOT_DHT=on, unset GOT_NO_TRACKER, pass --peer, "+
			"or ask the publisher for the link `got serve` prints, which carries its address",
			dhtx.ErrDiscoveryOff)
	}
	node, err := openSwarmNode()
	if err != nil {
		return nil, err
	}
	inner.AttachSwarm(dhtSwarm{node: node}, warn)
	return swarmSource{inner: inner, node: node, location: locatorString(outer)}, nil
}

// locatorString preserves the outer resolver's rendered locator, so a clone of
// a packed link still records the packed form as its origin.
func locatorString(outer fetch.Source) string {
	if s, ok := outer.(interface{ String() string }); ok {
		return s.String()
	}
	return ""
}

// openSwarmNode starts the DHT node a peer-less locator resolves through. The
// settings come from the environment, which is how flags reach both this
// process and the helper child process.
func openSwarmNode() (*dhtx.Node, error) {
	cfg, err := dhtx.FromEnv()
	if err != nil {
		return nil, err
	}
	return dhtx.New(cfg)
}

// dhtSwarm adapts a DHT node to the magnet source's Swarm seam. It implements
// the peer half through the bounded traversal a DHT resolution uses, so an
// empty first answer stays a retry rather than a verdict: a seeder announces
// asynchronously, and a freshly published swarm is invisible for a moment.
type dhtSwarm struct {
	node *dhtx.Node
}

// PeersFor returns the peers announced for one info-hash.
func (d dhtSwarm) PeersFor(ctx context.Context, infoHash string) ([]string, error) {
	return dhtx.PeersBounded(ctx, d.node, dhtx.DefaultTimeout, infoHash)
}

// Announce advertises the torrent port holding infoHash.
func (d dhtSwarm) Announce(infoHash string, port int) (func(), error) {
	return d.node.Announce(infoHash, port)
}

// swarmSource is what a peer-less locator resolves to: the magnet source with
// its swarm attached, plus the node this process opened for it. It carries the
// announce capability (a clone is a contribution) and owns the node's lifetime.
type swarmSource struct {
	inner *magnet.Source
	node  *dhtx.Node
	// location preserves the locator form's own rendering — the packed link,
	// the expanded magnet — so a clone records the locator it was given.
	location string
}

// Resolve resolves the locator.
func (s swarmSource) Resolve(ctx context.Context) (pointer.Snapshot, error) {
	return s.inner.Resolve(ctx)
}

// MetainfoFor returns metainfo bytes for a signed artifact info-hash.
func (s swarmSource) MetainfoFor(ctx context.Context, infoHash string) ([]byte, error) {
	return s.inner.MetainfoFor(ctx, infoHash)
}

// PeersFor exposes per-info-hash discovery to the fetch side.
func (s swarmSource) PeersFor(ctx context.Context, infoHash string) ([]string, error) {
	return s.inner.PeersFor(ctx, infoHash)
}

// Announce advertises a torrent this process holds through its node.
func (s swarmSource) Announce(infoHash string, port int) (func(), error) {
	return s.node.Announce(infoHash, port)
}

// String renders the locator, which is what a clone records as its origin.
func (s swarmSource) String() string {
	if s.location != "" {
		return s.location
	}
	return s.inner.String()
}

// Close releases the magnet source's peer and announces, then the node. Closing
// the node last: the announce set stops first, so nothing references a closed
// node.
func (s swarmSource) Close() error {
	err := s.inner.Close()
	if nodeErr := s.node.Close(); err == nil {
		err = nodeErr
	}
	return err
}
