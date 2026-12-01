// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or later

// This file owns source recovery (plan/daemon.md §3, steps 3–6): turning one
// registered source into the verified metainfos the transfer engine can seed.
// A candidate is only what its own directory describes: the metainfo must
// parse, and the bytes it names must exist beside it. Anything else is
// skipped — never seeded merely because a filename looks complete.

package daemon

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// maxCandidates bounds one source's recovery scan so a directory full of
// garbage cannot make recovery unbounded.
const maxCandidates = 4096

// PublisherTorrents lists the verified metainfos of one publisher git
// directory. Publisher content is seeded in place from the existing
// <git-dir>/got/data directory (§1.1): it is never copied into a daemon cache
// merely to make it seedable.
func PublisherTorrents(gitDir string) ([][]byte, error) {
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	return dataDirTorrents(dataDir)
}

// CacheTorrents lists the verified metainfos of one cache root. Pulled
// snapshots, chunks, and metainfo seed from the existing verified cache (§1.1).
func CacheTorrents(cacheRoot string) ([][]byte, error) {
	return dataDirTorrents(fetch.ChunkDir(cacheRoot))
}

// dataDirTorrents reads every *.torrent beside its payload in one seeding
// directory: a publisher data directory or a cache chunk directory, which
// share the <name> + <name>.torrent layout.
func dataDirTorrents(dir string) ([][]byte, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		// A source with no data yet — an init-only registration, or a cache
		// root before the first pull — has nothing to seed, which is valid.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".torrent") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if len(names) > maxCandidates {
		names = names[:maxCandidates]
	}
	metainfos := make([][]byte, 0, len(names))
	for _, name := range names {
		miBytes, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		info, err := artifact.Parse(miBytes)
		if err != nil {
			// Unparseable candidates are skipped: recovery reports what it
			// kept rather than failing the whole source.
			continue
		}
		// The payload must exist beside the metainfo. Existence here is the
		// cheap gate; full verification happens when the engine seeds.
		if fi, err := os.Stat(filepath.Join(dir, info.Name)); err != nil || fi.IsDir() {
			continue
		}
		metainfos = append(metainfos, miBytes)
	}
	return metainfos, nil
}
