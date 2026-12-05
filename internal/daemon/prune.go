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
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pijalu/got/internal/cache"
	"github.com/pijalu/got/internal/fetch"
	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
)

// PruneCache runs one coordinated prune of the selected local cache root:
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
func (s *server) PruneCache(ctx context.Context, requestedRoot string, keep int, dryRun bool) (cache.PruneResult, error) {
	if s.reg == nil {
		return cache.PruneResult{}, fmt.Errorf("registry is not loaded")
	}
	cacheRoot, err := s.cacheRootForPrune(requestedRoot)
	if err != nil {
		return cache.PruneResult{}, err
	}
	chunkDir := fetch.ChunkDir(cacheRoot)
	// Step 1: quiesce. Only cache-root seeds stop; publisher seeds in their
	// own directories keep serving through the prune.
	released, err := s.engine.ReleaseRoot(chunkDir)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("quiesce cache seeds: %w", err)
	}
	// Step 2: the exclusive prune. With no engine torrent bound to the
	// directory, the exclusive lock cannot deadlock against the daemon.
	res, err := cache.Prune(cacheRoot, keep, dryRun)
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

// cacheRootForPrune keeps the selected root explicit instead of retargeting a
// prune to the daemon's startup cache. PruneRoot is local-IPC-only, so this is
// the same filesystem authority as the CLI's direct --cache operation; remote
// callers cannot supply host paths. Absolute names avoid resolving the CLI's
// relative path against the long-lived daemon's unrelated working directory.
func (s *server) cacheRootForPrune(requested string) (string, error) {
	if requested == "" {
		return s.cacheRoot, nil
	}
	if !filepath.IsAbs(requested) {
		return "", fmt.Errorf("prune cache root must be absolute: %s", requested)
	}
	return filepath.Clean(requested), nil
}

// PruneCacheWithLocal uses a compatible running daemon and falls back to the
// historical direct prune only when no local endpoint answers. A live but
// incompatible, draining, or unresponsive daemon is an error, and once the
// prune RPC starts every failure is returned without a direct retry.
func PruneCacheWithLocal(ctx context.Context, stateDir, cacheRoot string, keep int, dryRun bool) (cache.PruneResult, error) {
	_, probeErr := tryHealth(stateDir)
	if probeErr == nil {
		return PruneCacheRootLocal(ctx, stateDir, cacheRoot, keep, dryRun)
	}
	if errors.Is(probeErr, os.ErrNotExist) || status.Code(probeErr) == codes.Unavailable {
		return cache.Prune(cacheRoot, keep, dryRun)
	}
	return cache.PruneResult{}, fmt.Errorf("probe daemon for prune: %w", probeErr)
}

// PruneCacheLocal asks the local daemon to prune its startup cache. A caller
// in --no-daemon mode never calls this: it runs cache.Prune directly and
// reports lock conflicts (§9).
func PruneCacheLocal(ctx context.Context, stateDir string, keep int, dryRun bool) (cache.PruneResult, error) {
	return pruneCacheLocal(ctx, stateDir, "", keep, dryRun)
}

// PruneCacheRootLocal asks the local daemon to prune the same root the CLI
// named, never its implicit default. The absolute path is resolved before the
// RPC because the daemon's working directory is unrelated to the caller's.
func PruneCacheRootLocal(ctx context.Context, stateDir, cacheRoot string, keep int, dryRun bool) (cache.PruneResult, error) {
	absolute, err := filepath.Abs(cacheRoot)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("resolve prune cache root: %w", err)
	}
	return pruneCacheLocal(ctx, stateDir, absolute, keep, dryRun)
}

func pruneCacheLocal(ctx context.Context, stateDir, cacheRoot string, keep int, dryRun bool) (cache.PruneResult, error) {
	c, err := DialLocal(ctx, stateDir)
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("connect to daemon for prune (is it running? `got daemon start`): %w", err)
	}
	defer func() { _ = c.Close() }()
	var reply *gotdv1.PruneReply
	if cacheRoot == "" {
		reply, err = c.PruneCache(ctx, keep, dryRun)
	} else {
		reply, err = c.PruneCacheRoot(ctx, cacheRoot, keep, dryRun)
	}
	if err != nil {
		return cache.PruneResult{}, fmt.Errorf("coordinated prune: %w", err)
	}
	if reply.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		return cache.PruneResult{}, fmt.Errorf("prune: %s", reply.GetMessage())
	}
	res := cache.PruneResult{Bytes: reply.GetRemovedBytes(), Kept: make(map[string][]int64, len(reply.GetKept()))}
	if len(reply.GetRemovals()) > 0 {
		for _, removal := range reply.GetRemovals() {
			res.Removals = append(res.Removals, cache.Removal{
				Path: removal.GetPath(), Bytes: removal.GetBytes(), Reason: removal.GetReason(),
			})
		}
	} else {
		// Compatibility with the original Prune RPC, whose report carried only
		// paths and total bytes. PruneRoot always returns the detailed form.
		for _, path := range reply.GetRemovedPaths() {
			res.Removals = append(res.Removals, cache.Removal{Path: path, Reason: "prune"})
		}
	}
	for _, kept := range reply.GetKept() {
		res.Kept[kept.GetRepository()] = append([]int64(nil), kept.GetSequences()...)
	}
	return res, nil
}
