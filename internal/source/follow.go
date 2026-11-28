// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source

// This file implements the `follow:` modifier: a locator that names a repository
// *and* pins one of its publications, resolved by asking for the newest publication
// first and falling back to the pinned one. It exists because the two halves of the
// obvious workflow disagree about which publication is meant.
//
//	got clone gotp1:… dir      # the link pins one publication: reproducible
//	got pull                   # …and this should follow the newest
//
// `got clone` records the link it was given with this modifier in front of it, so the
// clone itself is exactly what was shared while later fetches follow the repository.
// Nothing about verification changes: both halves run the same pipeline, and the
// sequence rule is enforced against the cache either way.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

// FollowPrefix marks a locator that should follow the newest publication of the
// repository it names, using the publication it pins as a fallback.
const FollowPrefix = "follow:"

// Follow builds the resolver for a `follow:` locator. The inner locator supplies the
// repository identity (so the newest publication can be asked for by name) and the
// peer hints (so name resolution works on a network where the DHT advertises an
// address this machine cannot dial back). When either half is unavailable the other
// still answers: a name lookup that finds nobody falls back to the pinned
// publication, and a pin whose peers are gone still resolves by name.
func Follow(inner, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	pinned, err := For(inner, cacheRoot, timeout, warn)
	if err != nil {
		return nil, err
	}
	repoID := RepositoryOf(inner)
	if repoID == "" {
		// Nothing in the locator names the repository, so there is nothing to ask
		// the DHT for: the pin is all there is.
		return pinned, nil
	}
	// Compute the hints first: name resolution needs them, and the pin is where they
	// come from — the DHT cannot tell a publisher its own LAN address.
	hints := PeersOf(inner)
	newest, err := dhtWith(repoID, cacheRoot, timeout, warn, hints)
	if err != nil {
		// Discovery is unavailable — the user asked for offline, or the node could not
		// start. Following is an improvement over the pin, not a requirement, so the
		// pin answers instead of the command failing. A deliberate offline run stays
		// silent: the user already said no network, so warning about it every time is
		// noise; an attempt that failed is worth one line.
		if warn != nil && !errors.Is(err, dhtx.ErrDiscoveryOff) {
			warn(fmt.Sprintf("cannot follow %s (%v); using the publication the origin pins", repoID, err))
		}
		return pinned, nil
	}
	return &following{
		repoID: repoID,
		newest: newest,
		pinned: pinned,
		hints:  hints,
		warn:   warn,
	}, nil
}

// following asks for the newest publication first and keeps the pinned one as a
// fallback. Both resolvers verify what they return; this type only decides which one
// is asked, so it can never admit bytes that the ordinary path would refuse.
type following struct {
	repoID string
	newest fetch.Source
	pinned fetch.Source
	hints  []string
	warn   func(string)
}

// Resolve tries the repository name first. A failure is reported and then ignored:
// "nobody answered for the name" is exactly the case the pin exists for.
func (f *following) Resolve(ctx context.Context) (pointer.Snapshot, error) {
	snap, err := f.newest.Resolve(ctx)
	if err == nil {
		return snap, nil
	}
	// The usual cause of a name lookup that reaches nobody is an address the DHT can
	// advertise but this machine cannot dial (routers rarely route a host back to its
	// own external address), so name the one flag that fixes it.
	f.warnf("following %s: %v; using the publication the origin pins "+
		"(if the publisher is on this network, add --peer ADDR and run again)", f.repoID, err)
	return f.pinned.Resolve(ctx)
}

// MetainfoFor follows the same order, so every chunk of the publication Resolve
// returned is fetched through the resolver that named it.
func (f *following) MetainfoFor(ctx context.Context, infoHash string) ([]byte, error) {
	data, err := f.newest.MetainfoFor(ctx, infoHash)
	if err == nil {
		return data, nil
	}
	return f.pinned.MetainfoFor(ctx, infoHash)
}

// Peers reports the hints the origin carries, which the caller merges into the
// transfer so a pinned publication stays reachable when the name resolves to an
// address this machine cannot dial.
func (f *following) Peers() []string { return append([]string(nil), f.hints...) }

// String renders the locator this resolver was built from, so a clone URL keeps
// saying "follow this repository".
func (f *following) String() string { return FollowPrefix + f.repoID }

// Close releases both resolvers; a discovery-backed source holds a socket.
func (f *following) Close() error {
	fetch.CloseSource(f.newest)
	fetch.CloseSource(f.pinned)
	return nil
}

// warnf reports one line, because a silent fallback looks like a lucky guess.
func (f *following) warnf(format string, args ...any) {
	if f.warn != nil {
		f.warn(fmt.Sprintf(format, args...))
	}
}

// RepositoryOf returns the repository ID a locator names, or "" when it names none.
// It reads the locator and nothing else: no file is opened except by the torrent-file
// and pointer branches, which are local reads of documents the caller already points
// at.
func RepositoryOf(locator string) string {
	target := strings.TrimPrefix(strings.TrimPrefix(locator, Prefix), FollowPrefix)
	switch {
	case strings.HasPrefix(target, packed.Prefix):
		link, err := packed.Parse(target)
		if err != nil {
			return ""
		}
		return link.Repository()
	case strings.HasPrefix(target, magnet.Scheme):
		link, err := magnet.Parse(target)
		if err != nil {
			return ""
		}
		return repositoryOfName(link.Name)
	case strings.HasSuffix(target, torrentfile.Suffix):
		file, err := torrentfile.Read(target)
		if err != nil {
			return ""
		}
		return repositoryOfName(file.Info.Name)
	case strings.HasPrefix(target, "got1") && !NamesFile(target):
		// A repository ID resolves by name. An existing file with a `got1`-prefixed
		// name is not one: the disk wins, so it falls through and is read as a pointer.
		if !IsRepoID(target) {
			return ""
		}
		return target
	}
	// A pointer file is the remaining form: it names the repository in its own
	// document, so read it. Anything that is not a pointer leaves "".
	if ptr, err := pointer.ReadFile(strings.TrimPrefix(target, "file:")); err == nil {
		return ptr.Repository
	}
	return ""
}

// repositoryOfName extracts the repository ID from a snapshot torrent name, which
// every got link and torrent file carries: `<repoID>.<sequence>.snapshot.json`.
func repositoryOfName(name string) string {
	repository, _, err := magnet.SplitSnapshotName(name)
	if err != nil {
		return ""
	}
	return repository
}

// PeersOf returns the peer hints a locator carries, or nil. It is what makes a
// follow locator work on a LAN: the publisher's dialable address travels with the
// link, while the DHT can only advertise what it sees from outside.
func PeersOf(locator string) []string {
	target := strings.TrimPrefix(strings.TrimPrefix(locator, Prefix), FollowPrefix)
	switch {
	case strings.HasPrefix(target, packed.Prefix):
		link, err := packed.Parse(target)
		if err != nil {
			return nil
		}
		return link.Peers
	case strings.HasPrefix(target, magnet.Scheme):
		link, err := magnet.Parse(target)
		if err != nil {
			return nil
		}
		return link.Peers
	case strings.HasSuffix(target, torrentfile.Suffix):
		file, err := torrentfile.Read(target)
		if err != nil {
			return nil
		}
		return file.Peers
	}
	if ptr, err := pointer.ReadFile(strings.TrimPrefix(target, "file:")); err == nil {
		return ptr.Peers
	}
	return nil
}
