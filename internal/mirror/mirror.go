// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package mirror builds the bare Git mirror a verified snapshot is applied to.
//
// Each signed chunk is a self-contained Git pack, so the mirror is built by
// handing every pack to the engine's index-pack and letting Git decide what the
// objects mean; the refs are then reconciled to exactly the signed map, the
// result is checked, and the staging directory is swapped into place. Nothing
// here decides what the bytes mean — the snapshot does; this package only makes
// Git agree with it, or leaves nothing behind.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// ErrRefMismatch reports a mirror whose refs disagree with the signed snapshot.
var ErrRefMismatch = errors.New("mirror refs do not match the snapshot")

// Build applies the signed snapshot to a freshly built bare mirror and swaps
// it into place only after every check passes.
//
// The runner is opened by the caller, which owns engine selection. Whatever way
// the build fails, the caller's cache directory must not keep the half-built
// staging mirror: the next attempt would start from garbage, and the cache
// would accumulate dead directories.
func Build(ctx context.Context, runner gitops.Ops, dir string, snap *snapshot.Snapshot,
	mirrorDir string, chunks map[string]string,
) error {
	staging := fmt.Sprintf("%s.new-%d", mirrorDir, os.Getpid())
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("clear staging mirror: %w", err)
	}
	swapped := false
	defer func() {
		if !swapped {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := runner.InitMirror(ctx, staging); err != nil {
		return err
	}
	if err := indexChunks(ctx, runner, staging, snap, chunks); err != nil {
		return err
	}
	if err := runner.ReconcileRefs(ctx, staging, snap.Head.Ref, snap.Refs); err != nil {
		return err
	}
	if err := runner.Fsck(ctx, staging); err != nil {
		return err
	}
	applied, err := runner.CurrentRefs(ctx, staging)
	if err != nil {
		return err
	}
	if err := EqualRefs(applied, snap.Refs); err != nil {
		return fmt.Errorf("%w: %v", ErrRefMismatch, err)
	}
	if err := swapMirror(staging, mirrorDir); err != nil {
		return err
	}
	// The swap moved staging into place; keep the deferred cleanup off it.
	swapped = true
	return nil
}

// indexChunks installs every downloaded chunk into the staging mirror, checking
// each file against the signed digest first: index-pack would happily accept a
// well-formed pack that is not the one the snapshot signed.
func indexChunks(ctx context.Context, runner gitops.Ops, staging string, snap *snapshot.Snapshot,
	chunks map[string]string,
) error {
	for _, want := range snap.Artifacts {
		path := chunks[want.InfoHash]
		if path == "" {
			return fmt.Errorf("%w: chunk %s was not downloaded", torrentx.ErrArtifactMismatch, want.InfoHash)
		}
		if !matchesSigned(path, want) {
			return fmt.Errorf("%w: chunk %s does not match the signed digest", torrentx.ErrArtifactMismatch, want.InfoHash)
		}
		if err := runner.IndexPack(ctx, staging, path); err != nil {
			return err
		}
	}
	return nil
}

// matchesSigned reports whether a cached file is exactly the signed artifact.
func matchesSigned(path string, want snapshot.Artifact) bool {
	digest, size, err := fsx.HashFile(path)
	return err == nil && digest == want.SHA256 && size == want.Size
}

// swapMirror replaces mirrorDir with staging, restoring the previous mirror if
// the swap fails. A failed fetch therefore never leaves an unusable mirror.
func swapMirror(staging, mirrorDir string) error {
	previous := mirrorDir + ".old"
	if err := os.RemoveAll(previous); err != nil {
		return fmt.Errorf("clear previous mirror backup: %w", err)
	}
	hadPrevious := false
	if _, err := os.Stat(mirrorDir); err == nil {
		if err := os.Rename(mirrorDir, previous); err != nil {
			return fmt.Errorf("set aside previous mirror: %w", err)
		}
		hadPrevious = true
	}
	if err := os.Rename(staging, mirrorDir); err != nil {
		if hadPrevious {
			_ = os.Rename(previous, mirrorDir)
		}
		return fmt.Errorf("install new mirror: %w", err)
	}
	if hadPrevious {
		_ = os.RemoveAll(previous)
	}
	return nil
}

// EqualRefs reports any ref the mirror failed to reproduce exactly. The signed
// ref map is the contract: an extra, missing or moved ref is a mismatch.
func EqualRefs(applied, want map[string]string) error {
	if len(applied) != len(want) {
		return fmt.Errorf("mirror has %d refs, the signed snapshot has %d", len(applied), len(want))
	}
	for name, oid := range want {
		if applied[name] != oid {
			return fmt.Errorf("mirror put %s at %q, the signed snapshot says %s", applied[name], name, oid)
		}
	}
	return nil
}
