// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package source turns a locator into the resolver that fetch consumes.
//
// Five locator forms exist and each one only says where the bytes are: a pointer
// file (a local path or file: URL), a magnet link (the info-hash of the signed
// snapshot torrent plus peer hints), a packed link (the same facts in about 160
// characters for got2), a `.torrent` file (the conventional BitTorrent document,
// carrying the same info-hash and the publisher's addresses) and a bare repository
// ID (`got2…`, or legacy `got1…`), which is resolved through the DHT. None of them
// is a trust root — the snapshot
// signature and the signed digests decide what is accepted — so this package is
// deliberately small: it maps a string to a resolver and never inspects content.
//
// It is shared by the remote helper (which receives `got::…` URLs from Git) and by
// the CLI (which resolves the same forms and, for `got pull`, the origin URL a
// previous clone recorded).
package source

import (
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/swarm"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

// Prefix marks a got locator inside a Git remote URL. `got clone` writes it so a
// later `git fetch`, `git pull` or `got pull` re-resolves the same locator.
const Prefix = "got::"

// For maps one locator to a resolver. The url may carry the `got::` prefix or not,
// so the same value works as a remote URL and as a command-line argument.
//
// Routing is decided once, in classify.go's order: an explicit scheme first, then
// the disk — an existing regular file is read as a file even when its name starts
// with `got1` or `got2` — and only a non-file, well-formed repository ID goes to
// the DHT. A repository-like string that is neither is refused with the expected
// shape, instead of starting a search for a key that cannot exist.
//
// Discovery settings that the locator does not carry — explicit peers, a private
// bootstrap list — are read from the environment, which is how flags reach both
// this process and the helper child process.
func For(url, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	target := strings.TrimPrefix(url, Prefix)
	switch {
	case target == "":
		return nil, fmt.Errorf("locator is empty: give a pointer path, a magnet link, " +
			"a packed link, a torrent file or a repository id")
	case strings.HasPrefix(target, FollowPrefix):
		return Follow(strings.TrimPrefix(target, FollowPrefix), cacheRoot, timeout, warn)
	case strings.HasPrefix(target, magnet.Scheme):
		return MagnetFor(target, cacheRoot, timeout, warn)
	case packed.HasPrefix(target):
		return PackedFor(target, cacheRoot, timeout, warn)
	case strings.HasPrefix(target, "file:"):
		return fileSource(strings.TrimPrefix(target, "file:"), cacheRoot, timeout, warn)
	case strings.HasPrefix(target, "http://"), strings.HasPrefix(target, "https://"):
		// A pointer feed over HTTP would be a server in the path, which this
		// protocol does not have; say so instead of dialling it.
		return nil, fmt.Errorf("locator %q is a web URL: got has no pointer feed over HTTP, "+
			"use a pointer file, a magnet link, a torrent file or a repository id", url)
	case strings.HasSuffix(target, torrentfile.Suffix), NamesFile(target):
		return fileSource(target, cacheRoot, timeout, warn)
	case IsRepoID(target):
		return DHT(target, cacheRoot, timeout, warn)
	case LooksLikeRepoID(target):
		return nil, RepoIDError(target)
	default:
		return pointer.FileResolver{Path: target}, nil
	}
}

// fileSource resolves a locator that names a path: a `.torrent` suffix names a
// torrent document, anything else is read as a pointer file. The file: scheme is
// stripped before this runs, so `file:out.torrent` resolves like `out.torrent`.
func fileSource(path, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	if strings.HasSuffix(path, torrentfile.Suffix) {
		return TorrentFileFor(path, cacheRoot, timeout, warn)
	}
	return pointer.FileResolver{Path: path}, nil
}

// DHT resolves a bare repository ID through the signed BEP-44 item that names it.
// Discovery only decides what to request; the record it returns is signed by the
// Ed25519 discovery key and verified before use, never as a content trust root.
func DHT(repoID, cacheRoot string, timeout time.Duration, warn func(string)) (fetch.Source, error) {
	return dhtWith(repoID, cacheRoot, timeout, warn, nil)
}

// dhtWith is DHT plus extra peer hints, which is how a `follow:` locator keeps the
// publisher's dialable address: the DHT can only advertise what it sees from outside,
// and a host on the same LAN usually cannot dial that address back.
func dhtWith(repoID, cacheRoot string, timeout time.Duration, warn func(string), extra []string) (fetch.Source, error) {
	resolver, err := dhtx.NewResolver(cacheRoot, repoID, timeout)
	if err != nil {
		// dhtx already names the remedy, so do not stack a second copy of it: say which
		// locator failed and pass the reason through unchanged.
		return nil, fmt.Errorf("resolve %s: %w", repoID, err)
	}
	resolver.Peers = append(swarm.FromEnv(), extra...)
	resolver.Warn = warn
	return resolver, nil
}
