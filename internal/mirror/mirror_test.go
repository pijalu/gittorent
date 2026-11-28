// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package mirror_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/mirror"
	"github.com/pijalu/gittorent/internal/snapshot"
)

// failingRunner is a real engine with one operation replaced by an error, so a
// test can reach a failure path that a healthy repository cannot produce.
type failingRunner struct {
	gitops.Ops
	onCurrentRefs func() error
	onReconcile   func() error
}

func (f *failingRunner) CurrentRefs(ctx context.Context, dir string) (map[string]string, error) {
	if f.onCurrentRefs != nil {
		if err := f.onCurrentRefs(); err != nil {
			return nil, err
		}
	}
	return f.Ops.CurrentRefs(ctx, dir)
}

func (f *failingRunner) ReconcileRefs(ctx context.Context, dir, headRef string, refs map[string]string) error {
	if f.onReconcile != nil {
		if err := f.onReconcile(); err != nil {
			return err
		}
	}
	return f.Ops.ReconcileRefs(ctx, dir, headRef, refs)
}

// snapFromWorktree derives a snapshot view of a real worktree: head ref + OID
// and the public ref map, with one base artifact naming the chunk the happy
// path packs from the same worktree.
func snapFromWorktree(t *testing.T, work string, artifacts []snapshot.Artifact) *snapshot.Snapshot {
	t.Helper()
	ctx := context.Background()
	engine, err := gitengine.Open(ctx)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	gitDir := strings.TrimSpace(gittest.Git(t, work, "rev-parse", "--absolute-git-dir"))
	repo, err := engine.Open(ctx, gitDir)
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	refSet, err := repo.PublicRefs(ctx)
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	return &snapshot.Snapshot{
		Repository: "got1TESTSTUBSTUBSTUBSTUBSTUBSTUBSTUBSTUB234",
		Sequence:   1,
		Head:       snapshot.Head{Ref: refSet.Head, OID: refSet.OID},
		Refs:       refSet.Refs,
		Artifacts:  artifacts,
	}
}

// TestBuildLeavesNoStagingBehind pins the cleanup contract: whatever way the
// build fails, the caller's cache directory must not keep a half-built mirror.
// The ReconcileRefs failure was always cleaned; a CurrentRefs failure and the
// ref-mismatch refusal leaked the staging directory until the defer was added.
func TestBuildLeavesNoStagingBehind(t *testing.T) {
	ctx := context.Background()
	engine, err := gitengine.Open(ctx)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	work := filepath.Join(t.TempDir(), "seed")
	gittest.InitWorktree(t, work, "main")
	snap := snapFromWorktree(t, work, nil)
	cases := []struct {
		name string
		wrap func(real gitops.Ops) gitops.Ops
	}{
		{
			name: "current refs fail",
			wrap: func(real gitops.Ops) gitops.Ops {
				return &failingRunner{Ops: real, onCurrentRefs: func() error {
					return errors.New("git for-each-ref exploded")
				}}
			},
		},
		{
			name: "applied refs disagree with the snapshot",
			wrap: func(real gitops.Ops) gitops.Ops {
				// Reconcile nothing, so CurrentRefs sees an empty mirror that
				// cannot match the snapshot's ref map.
				return &failingRunner{Ops: real, onReconcile: func() error { return nil }}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			mirrorDir := filepath.Join(cache, "mirror.git")
			err := mirror.Build(ctx, tc.wrap(engine), cache, snap, mirrorDir, nil)
			if err == nil {
				t.Fatal("Build succeeded on a poisoned runner")
			}
			assertNoStagingMirror(t, cache, mirrorDir, tc.name)
		})
	}
}

// assertNoStagingMirror checks the cache a failed build ran in: no staging
// directory may remain and the final mirror must not have been installed.
func assertNoStagingMirror(t *testing.T, cache, mirrorDir, why string) {
	t.Helper()
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "mirror.git.new-") {
			t.Fatalf("staging mirror %s left behind after %q", entry.Name(), why)
		}
	}
	if _, statErr := os.Stat(mirrorDir); !os.IsNotExist(statErr) {
		t.Fatalf("mirror.git must not exist after a failed build (%s), stat err: %v", why, statErr)
	}
}

// TestBuildInstallsVerifiedMirror is the happy path over a real engine: the
// commit objects are packed into a chunk, indexed into the staging mirror, the
// refs are reconciled to the snapshot's map, and the result is swapped into
// place at mirror.git with nothing left over.
func TestBuildInstallsVerifiedMirror(t *testing.T) {
	ctx := context.Background()
	engine, err := gitengine.Open(ctx)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	root := t.TempDir()
	work := filepath.Join(root, "seed")
	gittest.InitWorktree(t, work, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, work, "rev-parse", "--absolute-git-dir"))

	packPath := packHeadObjects(t, ctx, engine, gitDir, root)

	// The artifact the snapshot names must describe the pack exactly: same
	// SHA-256, same size, and an info-hash that keys the chunks map.
	digest, size, err := fsx.HashFile(packPath)
	if err != nil {
		t.Fatalf("hash chunk: %v", err)
	}
	artifact := snapshot.Artifact{
		Kind:     snapshot.KindGitPack,
		Role:     snapshot.RoleBase,
		InfoHash: "stub-info-hash",
		SHA256:   digest,
		Size:     size,
	}
	snap := snapFromWorktree(t, work, []snapshot.Artifact{artifact})

	cache := t.TempDir()
	mirrorDir := filepath.Join(cache, "mirror.git")
	chunks := map[string]string{"stub-info-hash": packPath}
	if err := mirror.Build(ctx, engine, cache, snap, mirrorDir, chunks); err != nil {
		t.Fatalf("Build: %v", err)
	}
	applied, err := engine.CurrentRefs(ctx, mirrorDir)
	if err != nil {
		t.Fatalf("CurrentRefs on the installed mirror: %v", err)
	}
	if err := mirror.EqualRefs(applied, snap.Refs); err != nil {
		t.Fatalf("installed mirror does not match the snapshot: %v", err)
	}
	// The swap must not leave the staging directory or the .old backup behind.
	assertNoSwapResidue(t, cache)
}

// packHeadObjects packs the worktree's HEAD-reachable objects into the cache and
// returns the pack's path, which the test then hands to Build as its one chunk.
func packHeadObjects(t *testing.T, ctx context.Context, engine gitops.Ops, gitDir, root string) string {
	t.Helper()
	ids, err := engine.ReachableObjects(ctx, gitDir, []string{"HEAD"})
	if err != nil {
		t.Fatalf("ReachableObjects: %v", err)
	}
	var pack bytes.Buffer
	if err := engine.PackObjects(ctx, gitDir, &pack, ids); err != nil {
		t.Fatalf("PackObjects: %v", err)
	}
	packPath := filepath.Join(root, "chunk.pack")
	if err := os.WriteFile(packPath, pack.Bytes(), 0o600); err != nil {
		t.Fatalf("write chunk: %v", err)
	}
	return packPath
}

// assertNoSwapResidue proves a completed build left neither the staging
// directory nor the .old backup of the atomic swap behind.
func assertNoSwapResidue(t *testing.T, cache string) {
	t.Helper()
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "mirror.git.new-") || strings.HasPrefix(name, "mirror.git.old") {
			t.Fatalf("swap residue %s left behind", name)
		}
	}
}
