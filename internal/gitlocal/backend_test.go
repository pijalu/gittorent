// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gittest"
)

// TestBackendPacksAndIndexesWithoutCanonicalGit drives the whole ops set that
// publish and clone depend on — pack assembly, mirror init, pack indexing, ref
// reconciliation, integrity check — through the go-git backend alone, and then
// hands the resulting mirror to canonical git. Both halves matter: got must work
// with no git, and what it produces must still be a repository git opens.
func TestBackendPacksAndIndexesWithoutCanonicalGit(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	work := filepath.Join(root, "work")
	authorBackendRepo(t, work)
	backend := NewBackend()

	opened, err := backend.Open(ctx, work)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	refSet, err := opened.PublicRefs(ctx)
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	if refSet.Head != "refs/heads/main" {
		t.Fatalf("head = %q, want refs/heads/main", refSet.Head)
	}
	mirror := materialiseMirror(t, backend, opened.GitDir(), root, refSet.Refs)
	requireMirrorMatches(t, backend, mirror, refSet)
	requireCanonicalGitReadsMirror(t, mirror)
}

// materialiseMirror packs the repository's reachable objects and rebuilds a bare
// mirror from that pack alone — the publish-side and clone-side ops in one pass.
func materialiseMirror(t *testing.T, backend *Backend, gitDir, root string, want map[string]string) string {
	t.Helper()
	ctx := context.Background()
	ids, err := backend.ReachableObjects(ctx, gitDir, []string{"refs/heads/main"})
	if err != nil {
		t.Fatalf("ReachableObjects: %v", err)
	}
	if len(ids) < 3 {
		t.Fatalf("reachable objects = %v, want at least commit+tree+blob", ids)
	}
	var pack bytes.Buffer
	if err := backend.PackObjects(ctx, gitDir, &pack, ids); err != nil {
		t.Fatalf("PackObjects: %v", err)
	}
	mirror := filepath.Join(root, "mirror.git")
	if err := backend.InitMirror(ctx, mirror); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	packPath := filepath.Join(root, "chunk.pack")
	if err := os.WriteFile(packPath, pack.Bytes(), 0o600); err != nil {
		t.Fatalf("write pack: %v", err)
	}
	if err := backend.IndexPack(ctx, mirror, packPath); err != nil {
		t.Fatalf("IndexPack: %v", err)
	}
	if err := backend.ReconcileRefs(ctx, mirror, "refs/heads/main", want); err != nil {
		t.Fatalf("ReconcileRefs: %v", err)
	}
	if err := backend.Fsck(ctx, mirror); err != nil {
		t.Fatalf("Fsck: %v", err)
	}
	return mirror
}

// requireMirrorMatches asserts the rebuilt mirror carries the authored ref.
func requireMirrorMatches(t *testing.T, backend *Backend, mirror string, want *gitops.RefSet) {
	t.Helper()
	applied, err := backend.CurrentRefs(context.Background(), mirror)
	if err != nil {
		t.Fatalf("CurrentRefs: %v", err)
	}
	if applied["refs/heads/main"] != want.Refs["refs/heads/main"] {
		t.Fatalf("mirror ref = %q, want %q", applied["refs/heads/main"], want.Refs["refs/heads/main"])
	}
}

// requireCanonicalGitReadsMirror hands the backend-built mirror to real git: the
// interoperability half of the rule survives the second engine.
func requireCanonicalGitReadsMirror(t *testing.T, mirror string) {
	t.Helper()
	gittest.Git(t, mirror, "fsck", "--strict", "--no-dangling", "--no-progress")
	if got := strings.TrimSpace(gittest.Git(t, mirror, "show", "refs/heads/main:README.md")); got != "# backend" {
		t.Fatalf("mirror content = %q, want the file the backend committed", got)
	}
}

// TestBackendPackBytesAreDeterministic pins the guarantee chunk names rest on:
// the same object list packed twice produces identical bytes.
func TestBackendPackBytesAreDeterministic(t *testing.T) {
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	authorBackendRepo(t, work)
	backend := NewBackend()

	opened, err := backend.Open(ctx, work)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ids, err := backend.ReachableObjects(ctx, opened.GitDir(), []string{"refs/heads/main"})
	if err != nil {
		t.Fatalf("ReachableObjects: %v", err)
	}
	first, second := &bytes.Buffer{}, &bytes.Buffer{}
	if err := backend.PackObjects(ctx, opened.GitDir(), first, ids); err != nil {
		t.Fatalf("PackObjects: %v", err)
	}
	if err := backend.PackObjects(ctx, opened.GitDir(), second, ids); err != nil {
		t.Fatalf("PackObjects: %v", err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("two packs of the same object list differ; chunk names would not be content addresses")
	}
}

// TestBackendFsckRejectsCorruptObject proves the built-in integrity check is a
// real check: corrupt one byte of a loose object and it must fail, or a client
// without git would verify nothing.
func TestBackendFsckRejectsCorruptObject(t *testing.T) {
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	authorBackendRepo(t, work)
	backend := NewBackend()
	opened, err := backend.Open(ctx, work)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := backend.Fsck(ctx, opened.GitDir()); err != nil {
		t.Fatalf("Fsck on an intact repository: %v", err)
	}
	corruptOneObject(t, opened.GitDir())
	if err := backend.Fsck(ctx, opened.GitDir()); err == nil {
		t.Fatal("Fsck accepted a repository with a corrupted object")
	}
}

// TestBackendFsckRejectsMissingObject proves an incomplete repository is refused:
// a ref that points at a commit whose tree is absent must fail, not pass quietly.
func TestBackendFsckRejectsMissingObject(t *testing.T) {
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	authorBackendRepo(t, work)
	backend := NewBackend()
	opened, err := backend.Open(ctx, work)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	removeOneObject(t, opened.GitDir())
	if err := backend.Fsck(ctx, opened.GitDir()); err == nil {
		t.Fatal("Fsck accepted a repository with a missing object")
	}
}

// authorBackendRepo creates a repository with one commit through the backend.
func authorBackendRepo(t *testing.T, dir string) *Repo {
	t.Helper()
	repo, err := Init(dir, InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := repo.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("identity: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# backend\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := repo.Add("README.md"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := repo.Commit("initial commit", CommitOptions{}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	return repo
}

// corruptOneObject flips a byte inside the first loose object it finds.
func corruptOneObject(t *testing.T, gitDir string) {
	t.Helper()
	path := firstLooseObject(t, gitDir)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	content[len(content)-1] ^= 0xff
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// removeOneObject deletes the first loose object it finds.
func removeOneObject(t *testing.T, gitDir string) {
	t.Helper()
	if err := os.Remove(firstLooseObject(t, gitDir)); err != nil {
		t.Fatalf("remove object: %v", err)
	}
}

// firstLooseObject returns one loose object file path.
func firstLooseObject(t *testing.T, gitDir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(gitDir, "objects", "??", "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no loose objects under %s (err %v)", gitDir, err)
	}
	return files[0]
}
