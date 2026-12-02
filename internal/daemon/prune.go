// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// This file owns coordinated cache pruning (plan/daemon.md §9): prune is the
// one cache-wide destructive pass and takes the cache root's exclusive lock,
// while seeding holds shared interest in the same directory for its whole
// life. The daemon therefore mediates: quiesce the torrents bound to the
// cache root, run the existing exclusive prune procedure, then rescan what
// survived and resume seeding. A direct --no-daemon prune never contacts the
// daemon and reports lock conflicts instead of corrupting state.

package daemon

import (
	"context"
	"fmt"

	"github.com/pijalu/gittorent/internal/cache"
	"github.com/pijalu/gittorent/internal/fetch"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// PruneCache runs one coordinated prune of the daemon's owned cache root:
//
//  1. quiesce every torrent whose bytes come from the cache's chunk
//     directory (publisher sources seed from their own directories and are
//     untouched, so their seeds never stop);
//  2. let the existing cache.Prune take the exclusive lock and run;
//  3. rescan the registered sources and re-seed exactly what survived.
//
// The daemon never upgrades a held lock recursively and never deletes a live
// torrent's data: by the time the exclusive lock is taken, no engine torrent
// is bound to the cache directory.
func (s *server) PruneCache(ctx context.Context, keep int, dryRun bool) (cache.PruneResult, error) {
	if s.reg == nil {
		return cache.PruneResult{}, fmt.Errorf("registry is not loaded")
	}
	chunkDir := fetch.ChunkDir(s.cacheRoot)
	// Step 1: quiesce. Only cache-root seeds stop; publisher seeds in their
	// own directories keep serving through the prune.
	released, err := s.engine.ReleaseRoot(chunkDir)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("quiesce cache seeds: %w", err)
	}
	// Step 2: the exclusive prune. With no engine torrent bound to the
	// directory, the exclusive lock cannot deadlock against the daemon.
	res, err := cache.Prune(s.cacheRoot, keep, dryRun)
	// Step 3: rescan and resume, even when the prune failed — the quiesced
	// torrents must not stay silently dropped because a prune errored.
	s.resumeAfterPrune(ctx, chunkDir, released)
	if err != nil {
		return res, err
	}
	return res, nil
}

// resumeAfterPrune re-seeds what the quiesce released. Candidates whose bytes
// the prune removed fail verification inside Seed and are skipped: the prune
// decided they are not needed, and recovery never re-advertises bytes that no
// longer exist. A cache record's persisted seed set is rebuilt from what the
// registry's cache roots now offer.
func (s *server) resumeAfterPrune(ctx context.Context, chunkDir string, released [][]byte) {
	resumed := 0
	for _, mi := range released {
		if _, err := s.engine.Seed(ctx, chunkDir, mi); err != nil {
			continue
		}
		resumed++
	}
	if resumed == len(released) {
		return
	}
	// Some released torrents did not survive the prune: rebuild every cache
	// record's seed bookkeeping from the sources that still verify, so the
	// daemon's serving claims match what the engine holds.
	for _, rec := range s.reg.List() {
		if rec.Kind != KindCache {
			continue
		}
		if err := s.seedRecord(&rec); err != nil {
			_ = s.reg.MarkResult(rec.ID, err)
		}
	}
}

// PruneCacheLocal asks the local daemon to run one coordinated prune. A
// caller in --no-daemon mode never calls this: it runs cache.Prune directly
// and reports lock conflicts (§9).
func PruneCacheLocal(ctx context.Context, stateDir string, keep int, dryRun bool) (cache.PruneResult, error) {
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("connect to daemon for prune (is it running? `got daemon start`): %w", err)
	}
	defer func() { _ = c.Close() }()
	reply, err := c.PruneCache(ctx, keep, dryRun)
	if err != nil {
		return cache.PruneResult{}, err
	}
	if reply.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		return cache.PruneResult{}, fmt.Errorf("prune: %s", reply.GetMessage())
	}
	res := cache.PruneResult{Bytes: reply.GetRemovedBytes()}
	for _, path := range reply.GetRemovedPaths() {
		res.Removals = append(res.Removals, cache.Removal{Path: path, Reason: "prune"})
	}
	return res, nil
}
