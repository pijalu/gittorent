// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/gitx"
)

// TestEnginesCrossThePackBoundary is the cross-engine proof behind the
// seeding guarantee: the same object set packed by canonical git must verify
// through the built-in engine, and the built-in engine's pack must verify
// through real git — each engine is the other's acceptance gate. The packs
// themselves are expected to differ byte-for-byte: each engine is
// deterministic on its own, not mutually byte-identical. What must not
// differ is the object set they carry and the verdicts they reach.
func TestEnginesCrossThePackBoundary(t *testing.T) {
	skipWithoutCanonicalGit(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "src")
	gittest.InitWorktree(t, src, "main")
	head := gittest.Commit(t, src, "docs/deep/nested.txt", strings.Repeat("cross-engine bytes\n", 20), "second commit")

	canonical, err := gitx.New(ctx)
	if err != nil {
		t.Fatalf("canonical git: %v", err)
	}
	backend := NewBackend()
	opened, err := backend.Open(ctx, src)
	if err != nil {
		t.Fatalf("open with the built-in engine: %v", err)
	}

	gitIDs, err := canonical.ReachableObjects(ctx, src, []string{"refs/heads/main"})
	if err != nil {
		t.Fatalf("canonical ReachableObjects: %v", err)
	}
	localIDs, err := backend.ReachableObjects(ctx, opened.GitDir(), []string{"refs/heads/main"})
	if err != nil {
		t.Fatalf("built-in ReachableObjects: %v", err)
	}
	if !sameObjectIDs(gitIDs, localIDs) {
		t.Fatalf("the engines disagree on the reachable object set (%d vs %d objects)", len(gitIDs), len(localIDs))
	}

	packGit := packToFile(t, root, "canonical.pack", func(w *bytes.Buffer) error {
		return canonical.PackObjects(ctx, src, w, gitIDs)
	})
	packLocal := packToFile(t, root, "builtin.pack", func(w *bytes.Buffer) error {
		return backend.PackObjects(ctx, opened.GitDir(), w, localIDs)
	})
	t.Logf("canonical pack %d bytes, built-in pack %d bytes", fileSize(t, packGit), fileSize(t, packLocal))

	want := map[string]string{"refs/heads/main": head}

	// Canonical bytes, built-in verdict: what a git-less client receives.
	builtinMirror := filepath.Join(root, "builtin-mirror.git")
	requireMirrorBuilt(t, backend, builtinMirror, packGit, want)
	if got := strings.TrimSpace(gittest.Git(t, builtinMirror, "rev-parse", "refs/heads/main")); got != head {
		t.Fatalf("the built-in mirror names %q, want %q", got, head)
	}

	// Built-in bytes, canonical verdict: what a git-less publisher produced.
	canonicalMirror := filepath.Join(root, "canonical-mirror.git")
	requireMirrorBuilt(t, canonical, canonicalMirror, packLocal, want)
	if got := strings.TrimSpace(gittest.Git(t, canonicalMirror, "rev-parse", "refs/heads/main")); got != head {
		t.Fatalf("git reads ref %q from the built-in pack, want %q", got, head)
	}
	if got := gittest.Git(t, canonicalMirror, "show", "refs/heads/main:docs/deep/nested.txt"); got != strings.Repeat("cross-engine bytes\n", 20) {
		t.Fatalf("git reads the wrong content from the built-in pack: %q", got)
	}
}

// requireMirrorBuilt runs the fetch-side ops — init a bare mirror, index the
// pack, reconcile the refs, fsck — with ops as the engine and packPath as
// the only source of objects.
func requireMirrorBuilt(t *testing.T, ops gitops.Ops, mirror, packPath string, want map[string]string) {
	t.Helper()
	ctx := context.Background()
	if err := ops.InitMirror(ctx, mirror); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	if err := ops.IndexPack(ctx, mirror, packPath); err != nil {
		t.Fatalf("IndexPack: %v", err)
	}
	if err := ops.ReconcileRefs(ctx, mirror, "refs/heads/main", want); err != nil {
		t.Fatalf("ReconcileRefs: %v", err)
	}
	if err := ops.Fsck(ctx, mirror); err != nil {
		t.Fatalf("Fsck: %v", err)
	}
}

// packToFile packs through the given engine-specific closure and writes the
// bytes to root/name.
func packToFile(t *testing.T, root, name string, pack func(w *bytes.Buffer) error) string {
	t.Helper()
	var buf bytes.Buffer
	if err := pack(&buf); err != nil {
		t.Fatalf("pack %s: %v", name, err)
	}
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// sameObjectIDs reports whether both engines produced the same object set.
func sameObjectIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// fileSize returns a file's size in bytes.
func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Size()
}
