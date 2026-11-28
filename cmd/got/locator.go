// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

// This file owns the locator vocabulary of the CLI: how a flag or a positional
// argument becomes the single `got::` payload, and how that payload becomes a
// resolver. Every command that fetches goes through it, so `got clone gotp1:…`,
// `got clone --pointer P.json` and `got pull` cannot drift apart.

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
	"github.com/pijalu/gittorent/internal/pointer"
)

// cloneLocation turns the location flags into the single "got::" payload: an
// absolute pointer path, a magnet URI that carries everything else, a packed link,
// or a repository ID that only the DHT can turn into bytes.
func cloneLocation(pointerPath, magnetURI, packedURI, repoID string, rest []string) (location, target string, err error) {
	pointerPath, magnetURI, packedURI, repoID, rest = positionalLocator(pointerPath, magnetURI, packedURI, repoID, rest)
	if len(rest) == 0 || rest[0] == "" {
		return "", "", errors.New("clone requires a target directory")
	}
	location, err = locationFor(pointerPath, magnetURI, packedURI, repoID)
	return location, rest[0], err
}

// positionalLocator lifts a leading locator argument into the matching slot, which
// is what makes `got clone <locator> DIR` work: a pasted magnet link, a packed link
// or a repository ID all mean the same thing whether they arrive as a flag or as the
// first argument.
func positionalLocator(pointerPath, magnetURI, packedURI, repoID string, rest []string) (
	string, string, string, string, []string,
) {
	if pointerPath != "" || magnetURI != "" || packedURI != "" || repoID != "" || len(rest) == 0 {
		return pointerPath, magnetURI, packedURI, repoID, rest
	}
	first := rest[0]
	switch {
	case strings.HasPrefix(first, packed.Prefix):
		return pointerPath, magnetURI, first, repoID, rest[1:]
	case strings.HasPrefix(first, magnet.Scheme):
		return pointerPath, first, packedURI, repoID, rest[1:]
	case strings.HasPrefix(first, "got1"):
		return pointerPath, magnetURI, packedURI, first, rest[1:]
	}
	return pointerPath, magnetURI, packedURI, repoID, rest
}

// locationFor turns exactly one locator flag into the "got::" payload.
func locationFor(pointerPath, magnetURI, packedURI, repoID string) (string, error) {
	switch {
	case countNonEmpty(repoID, pointerPath, magnetURI, packedURI) != 1:
		return "", errors.New("give exactly one of --id, --pointer, --magnet or --packed")
	case repoID != "":
		if _, err := identity.ParseRepoID(repoID); err != nil {
			return "", err
		}
		return repoID, nil
	case packedURI != "":
		// Re-render the parsed link, so a re-shared link is canonical whatever
		// whitespace or padding it arrived with.
		link, err := packed.Parse(packedURI)
		if err != nil {
			return "", err
		}
		return link.String()
	case magnetURI != "":
		uri := bareMagnet(magnetURI)
		if _, err := magnet.Parse(uri); err != nil {
			return "", err
		}
		return uri, nil
	default:
		abs, err := filepath.Abs(pointerPath)
		if err != nil {
			return "", fmt.Errorf("resolve pointer path: %w", err)
		}
		return abs, nil
	}
}

// countNonEmpty counts the locators a caller supplied.
func countNonEmpty(values ...string) int {
	count := 0
	for _, value := range values {
		if value != "" {
			count++
		}
	}
	return count
}

// bareMagnet accepts a magnet link with or without the "got::" remote prefix, so
// the same string works in `git clone got::magnet:...` and in the flags.
func bareMagnet(uri string) string {
	return strings.TrimPrefix(uri, "got::")
}

// resolverFor builds the resolver the location flags name, so `got resolve`
// accepts the same locator forms as `got clone`.
func resolverFor(pointerPath, magnetURI, packedURI, repoID string, flags *dhtFlags, timeout time.Duration) (fetch.Source, error) {
	location, err := locationFor(pointerPath, magnetURI, packedURI, repoID)
	if err != nil {
		return nil, err
	}
	return resolverForLocation(location, flags, timeout)
}

// resolverForLocation builds the source for one `got::` payload. Every command that
// fetches goes through this mapping, so a locator means the same thing whether it
// arrived as a flag, as a positional argument, or as a `got::` remote URL.
func resolverForLocation(location string, flags *dhtFlags, timeout time.Duration) (fetch.Source, error) {
	switch {
	case strings.HasPrefix(location, magnet.Scheme):
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		return magnet.NewSource(location, cacheRoot, timeout)
	case strings.HasPrefix(location, packed.Prefix):
		cacheRoot, err := fetch.DefaultCacheRoot()
		if err != nil {
			return nil, err
		}
		return packed.NewSource(location, cacheRoot, timeout)
	case strings.HasPrefix(location, "got1"):
		// The node lives as long as the command; the process owns the socket.
		return dhtSource(location, flags, timeout)
	case location == "":
		return nil, errors.New("give exactly one of --id, --pointer, --magnet or --packed")
	default:
		return pointer.FileResolver{Path: location}, nil
	}
}
