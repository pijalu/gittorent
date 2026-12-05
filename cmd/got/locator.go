// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// This file owns the locator vocabulary of the CLI: how a flag or a positional
// argument becomes the single `got::` payload, and how that payload becomes a
// resolver. Every command that fetches goes through it, so `got clone gotp1:…`,
// `got clone --pointer P.json`, `got clone --torrent out.torrent` and `got pull`
// cannot drift apart.

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/got/internal/fetch"
	"github.com/pijalu/got/internal/identity"
	"github.com/pijalu/got/internal/magnet"
	"github.com/pijalu/got/internal/packed"
	"github.com/pijalu/got/internal/pointer"
	"github.com/pijalu/got/internal/source"
	"github.com/pijalu/got/internal/torrentfile"
)

// locators holds the locator flags every fetching command shares: exactly one of a
// pointer file, a magnet link, a packed link, a `.torrent` file or a repository ID.
// Keeping the set in one struct is what makes "exactly one locator" mean the same
// thing everywhere, and what lets a command offer all five with one call.
type locators struct {
	pointer string
	magnet  string
	packed  string
	torrent string
	repoID  string
}

// register adds the five locator flags to a command's flag set.
func (l *locators) register(fs *flag.FlagSet) {
	fs.StringVar(&l.pointer, "pointer", "", "pointer file to read")
	fs.StringVar(&l.magnet, "magnet", "", "magnet link (magnet:?xt=urn:btih:…)")
	fs.StringVar(&l.packed, "packed", "", "packed link (gotp1:…)")
	fs.StringVar(&l.torrent, "torrent", "", "torrent file (.torrent) naming the publication")
	fs.StringVar(&l.repoID, "id", "", "repository id (got1…) to resolve through the DHT")
}

// count reports how many locators the caller supplied.
func (l locators) count() int {
	count := 0
	for _, value := range []string{l.pointer, l.magnet, l.packed, l.torrent, l.repoID} {
		if value != "" {
			count++
		}
	}
	return count
}

// lifted moves a leading positional locator into its slot, which is what makes
// `got clone <paste> DIR` work: a pasted magnet link, packed link, torrent file,
// pointer path or repository ID all mean the same thing whether they arrive as a
// flag or as the first argument. An explicit flag wins, because that is what the
// user typed last. Routing follows source's order: the disk wins, so an existing
// file is read as a pointer or torrent even when its name starts with `got1`.
func (l locators) lifted(rest []string) (locators, []string) {
	if l.count() > 0 || len(rest) == 0 {
		return l, rest
	}
	first := rest[0]
	switch {
	case packed.HasPrefix(first):
		l.packed = first
	case strings.HasPrefix(first, magnet.Scheme):
		l.magnet = first
	case strings.HasSuffix(first, torrentfile.Suffix):
		l.torrent = first
	case source.NamesFile(first):
		l.pointer = first
	case source.IsRepoID(first), source.LooksLikeRepoID(first):
		// A well-formed ID resolves through the DHT; a malformed got1 ID
		// keeps the same slot so location() reports exactly what is wrong with it.
		l.repoID = first
	default:
		return l, rest
	}
	return l, rest[1:]
}

// location turns the one locator into the `got::` payload.
func (l locators) location() (string, error) {
	switch {
	case l.count() != 1:
		return "", errors.New("give exactly one of --pointer, --magnet, --packed, --torrent or --id")
	case l.repoID != "":
		if _, err := identity.ParseRepoID(l.repoID); err != nil {
			return "", err
		}
		return l.repoID, nil
	case l.packed != "":
		// Re-render the parsed link, so a re-shared link is canonical whatever
		// whitespace or padding it arrived with.
		link, err := packed.Parse(l.packed)
		if err != nil {
			return "", err
		}
		return link.String()
	case l.magnet != "":
		uri := bareMagnet(l.magnet)
		if _, err := magnet.Parse(uri); err != nil {
			return "", err
		}
		return uri, nil
	case l.torrent != "":
		return torrentLocation(l.torrent)
	default:
		return pointerLocation(l.pointer)
	}
}

// torrentLocation reads a `.torrent` document and returns the magnet link it names.
// The file's path is deliberately not the origin: a clone that recorded a path would
// break as soon as the file moved or the clone did, while the link carries the
// info-hash and the document's peer hints and keeps working.
func torrentLocation(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve torrent path: %w", err)
	}
	file, err := torrentfile.Read(abs)
	if err != nil {
		return "", err
	}
	return file.Magnet()
}

// pointerLocation absolutises a pointer path, because a clone records it and the
// record must not depend on the directory the command happened to run in.
func pointerLocation(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve pointer path: %w", err)
	}
	return abs, nil
}

// bareMagnet accepts a magnet link with or without the "got::" remote prefix, so
// the same string works in `git clone got::magnet:...` and in the flags.
func bareMagnet(uri string) string {
	return strings.TrimPrefix(uri, "got::")
}

// cloneLocation turns the locator flags into the single "got::" payload plus the
// target directory `got clone` creates.
func cloneLocation(loc locators, rest []string) (location, target string, err error) {
	loc, rest = loc.lifted(rest)
	if len(rest) > 1 {
		return "", "", errors.New("clone accepts at most one target directory")
	}
	if len(rest) == 1 {
		if rest[0] == "" {
			return "", "", errors.New("clone target directory cannot be empty")
		}
		location, err = loc.location()
		return location, rest[0], err
	}
	location, err = loc.location()
	if err != nil {
		return "", "", err
	}
	target = source.RepositoryOf(location)
	if !source.IsRepoID(target) {
		return "", "", errors.New("cannot infer a safe clone target directory; pass one explicitly")
	}
	return location, target, nil
}

// resolverFor builds the resolver the locator flags name, so `got resolve` accepts
// the same locator forms as `got clone`.
func resolverFor(loc locators, flags *dhtFlags, timeout time.Duration) (fetch.Source, error) {
	location, err := loc.location()
	if err != nil {
		return nil, err
	}
	return resolverForLocation(location, flags, timeout)
}

// resolverForLocation builds the source for one `got::` payload. Every command that
// fetches goes through this mapping, so a locator means the same thing whether it
// arrived as a flag, as a positional argument, or as a `got::` remote URL. Routing
// mirrors source.For: the disk wins over prefix routing, so an existing file with a
// `got1…` name is read as a pointer, and only a well-formed non-file ID reaches the
// DHT. The magnet-path forms go through source's constructors, so the peer-less
// rule — discovery attached, or refused with the remedy — is decided in exactly
// one place for the CLI and the remote helper alike.
func resolverForLocation(location string, flags *dhtFlags, timeout time.Duration) (fetch.Source, error) {
	switch {
	case packed.HasPrefix(location):
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		return source.PackedFor(location, cacheRoot, timeout, warn)
	case strings.HasPrefix(location, magnet.Scheme):
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		return source.MagnetFor(location, cacheRoot, timeout, warn)
	case strings.HasSuffix(location, torrentfile.Suffix), source.NamesFile(location):
		// A torrent suffix always names a document; any other existing file is a
		// pointer, even one whose name starts with got1. A clone records the link a
		// torrent file names, but a caller may still hand the file itself to a
		// command or to an origin URL, so the file path resolves too — with the
		// file's own metainfo, and therefore no metadata exchange.
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(location, torrentfile.Suffix) {
			return source.TorrentFileFor(location, cacheRoot, timeout, warn)
		}
		return pointer.FileResolver{Path: location}, nil
	case source.LooksLikeRepoID(location):
		// The node lives as long as the command; the process owns the socket.
		// A malformed ID is refused here, not searched for.
		if !source.IsRepoID(location) {
			return nil, source.RepoIDError(location)
		}
		return dhtSource(location, flags, timeout)
	case location == "":
		return nil, errors.New("give exactly one of --pointer, --magnet, --packed, --torrent or --id")
	default:
		return pointer.FileResolver{Path: location}, nil
	}
}
