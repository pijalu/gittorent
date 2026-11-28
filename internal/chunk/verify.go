// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package chunk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pijalu/gittorent/internal/gitops"
)

// Verify proves that the built chunks reconstruct exactly the ref state being
// published: it indexes every pack into a throwaway bare mirror, applies the refs,
// runs `git fsck --strict`, and requires the applied refs to equal want.
//
// This is the publisher-side twin of the consumer's build step, and it runs
// before the snapshot is signed so a publication can never name chunks that do
// not add up to a usable repository.
func Verify(ctx context.Context, runner gitops.Ops, scratchDir string, packs []Pack, headRef string, want map[string]string) error {
	mirror := filepath.Join(scratchDir, "verify.git")
	if err := os.RemoveAll(mirror); err != nil {
		return fmt.Errorf("clear verification mirror: %w", err)
	}
	if err := runner.InitMirror(ctx, mirror); err != nil {
		return err
	}
	for _, pack := range packs {
		if err := runner.IndexPack(ctx, mirror, pack.Path); err != nil {
			return err
		}
	}
	if err := runner.ReconcileRefs(ctx, mirror, headRef, want); err != nil {
		return err
	}
	if err := runner.Fsck(ctx, mirror); err != nil {
		return err
	}
	applied, err := runner.CurrentRefs(ctx, mirror)
	if err != nil {
		return err
	}
	if err := equalRefs(applied, want); err != nil {
		return err
	}
	return nil
}

// equalRefs reports any ref the mirror failed to reproduce exactly.
func equalRefs(applied, want map[string]string) error {
	if len(applied) != len(want) {
		return fmt.Errorf("chunks reproduce %d refs, the signed snapshot has %d", len(applied), len(want))
	}
	for name, oid := range want {
		if applied[name] != oid {
			return fmt.Errorf("chunk data put %s at %q, the signed snapshot says %s", name, applied[name], oid)
		}
	}
	return nil
}
