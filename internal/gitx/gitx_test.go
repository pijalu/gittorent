// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gittest"
)

func newRunner(t *testing.T) *Runner {
	t.Helper()
	r, err := New(context.Background())
	if err != nil {
		t.Fatalf("gitx.New: %v", err)
	}
	return r
}

func openRepo(t *testing.T, r *Runner, dir string) gitops.Repo {
	t.Helper()
	repo, err := r.Open(context.Background(), dir)
	if err != nil {
		t.Fatalf("open %s: %v", dir, err)
	}
	return repo
}

func TestVersion(t *testing.T) {
	r := newRunner(t)
	v, err := r.Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if compareVersions(v, MinVersion) < 0 {
		t.Fatalf("git version %s is below minimum %s", v, MinVersion)
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"2.40.0", "2.40.0", 0},
		{"2.56.1", "2.40.0", 1},
		{"2.39.9", "2.40.0", -1},
		{"3.0.0", "2.99.99", 1},
		{"2.56.1", "2.56", 1},
	}
	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestOpenWorktreeAndBare(t *testing.T) {
	r := newRunner(t)
	ctx := context.Background()
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	gittest.InitWorktree(t, work, "main")

	repo := openRepo(t, r, work)
	if repo.Bare() {
		t.Fatal("worktree reported as bare")
	}
	if !strings.HasSuffix(repo.GitDir(), ".git") {
		t.Fatalf("git dir %q does not look like a worktree .git", repo.GitDir())
	}

	bare := filepath.Join(dir, "bare.git")
	if err := r.InitMirror(ctx, bare); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	repo = openRepo(t, r, bare)
	if !repo.Bare() {
		t.Fatal("bare repository reported as non-bare")
	}
}

func TestOpenRejectsSHA256(t *testing.T) {
	r := newRunner(t)
	dir := filepath.Join(t.TempDir(), "sha256")
	if out, err := gittest.GitOutput("", "init", "-q", "--object-format=sha256", dir); err != nil {
		t.Skipf("git cannot create sha256 repositories here: %v\n%s", err, out)
	}
	_, err := r.Open(context.Background(), dir)
	if !errors.Is(err, ErrUnsupportedObjectFormat) {
		t.Fatalf("Open error = %v, want ErrUnsupportedObjectFormat", err)
	}
}

func TestPublicRefsFiltersNamespaces(t *testing.T) {
	r := newRunner(t)
	ctx := context.Background()
	work := filepath.Join(t.TempDir(), "work")
	head := gittest.InitWorktree(t, work, "main")
	gittest.Git(t, work, "tag", "-a", "v1", "-m", "release")
	gittest.Git(t, work, "branch", "feature/x")
	// Namespaces that must never be published.
	gittest.Git(t, work, "notes", "add", "-m", "note")
	gittest.Git(t, work, "update-ref", "refs/remotes/origin/main", head)
	gittest.Git(t, work, "update-ref", "refs/got-test/private", head)

	set, err := openRepo(t, r, work).PublicRefs(ctx)
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	if set.Head != "refs/heads/main" || set.OID != head {
		t.Fatalf("head = %s@%s, want refs/heads/main@%s", set.Head, set.OID, head)
	}
	for name := range set.Refs {
		if !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/tags/") {
			t.Errorf("unexpected published ref %q", name)
		}
	}
	want := []string{"refs/heads/main", "refs/heads/feature/x", "refs/tags/v1"}
	for _, name := range want {
		if _, ok := set.Refs[name]; !ok {
			t.Errorf("missing expected ref %q in %v", name, set.Refs)
		}
	}
	if len(set.Refs) != len(want) {
		t.Errorf("published %d refs, want %d: %v", len(set.Refs), len(want), set.Refs)
	}
}

func TestPublicRefsDetachedHeadFallsBackToBranch(t *testing.T) {
	r := newRunner(t)
	work := filepath.Join(t.TempDir(), "detached")
	head := gittest.InitWorktree(t, work, "main")
	gittest.Git(t, work, "checkout", "-q", "--detach")
	set, err := openRepo(t, r, work).PublicRefs(context.Background())
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	if set.Head != "refs/heads/main" {
		t.Fatalf("head = %q, want refs/heads/main", set.Head)
	}
	if set.OID != head {
		t.Fatalf("head oid = %q, want %q", set.OID, head)
	}
}

func TestPublicRefsEmptyRepo(t *testing.T) {
	r := newRunner(t)
	dir := filepath.Join(t.TempDir(), "empty")
	if err := r.InitMirror(context.Background(), dir); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	if _, err := openRepo(t, r, dir).PublicRefs(context.Background()); !errors.Is(err, ErrEmptyRepository) {
		t.Fatalf("PublicRefs error = %v, want ErrEmptyRepository", err)
	}
}

// TestExportExcludesSecretsAndUnreachableData reproduces the feasibility
// finding that a bundle export of selected refs cannot leak local
// configuration, hooks, unreachable objects, or private ref namespaces.
func TestExportExcludesSecretsAndUnreachableData(t *testing.T) {
	r := newRunner(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	head := gittest.InitWorktree(t, src, "main")

	gittest.Git(t, src, "config", "secret.value", "DO_NOT_PUBLISH")
	hook := filepath.Join(src, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho PRIVATE_HOOK\n"), 0o755); err != nil {
		t.Fatalf("write hook: %v", err)
	}
	gittest.Git(t, src, "tag", "-a", "v1", "-m", "release")
	gittest.Git(t, src, "notes", "add", "-m", "private note")

	unreachable := strings.TrimSpace(gittest.Git(t, src, "hash-object", "-w", "--stdin"))
	if unreachable == "" {
		t.Fatal("failed to write unreachable blob")
	}

	clone := publishAndClone(t, r, src, filepath.Join(dir, "mirror.git"), filepath.Join(dir, "clone"))
	assertExportIsClean(t, r, clone, head, unreachable)
}

// publishAndClone packs the objects reachable from src's published refs into a
// fresh mirror and clones that mirror, returning the clone directory.
func publishAndClone(t *testing.T, r *Runner, src, mirror, clone string) string {
	t.Helper()
	ctx := context.Background()
	repo := openRepo(t, r, src)
	set, err := repo.PublicRefs(ctx)
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	packPath := filepath.Join(t.TempDir(), "export.pack")
	packObjectsInto(t, r, repo.GitDir(), sortedKeys(set.Refs), packPath)
	if err := r.InitMirror(ctx, mirror); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	if err := r.IndexPack(ctx, mirror, packPath); err != nil {
		t.Fatalf("IndexPack: %v", err)
	}
	if err := r.ReconcileRefs(ctx, mirror, set.Head, set.Refs); err != nil {
		t.Fatalf("ReconcileRefs: %v", err)
	}
	if err := r.Fsck(ctx, mirror); err != nil {
		t.Fatalf("Fsck: %v", err)
	}
	gittest.Clone(t, mirror, clone)
	return clone
}

// packObjectsInto writes one self-contained pack of every object reachable from
// revs into path. It is the test-side stand-in for a published chunk set.
func packObjectsInto(t *testing.T, r *Runner, repoDir string, revs []string, path string) {
	t.Helper()
	ctx := context.Background()
	objects, err := r.ReachableObjects(ctx, repoDir, revs)
	if err != nil {
		t.Fatalf("ReachableObjects: %v", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("create pack %s: %v", path, err)
	}
	if err := r.PackObjects(ctx, repoDir, file, objects); err != nil {
		t.Fatalf("PackObjects: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close pack %s: %v", path, err)
	}
}

func assertExportIsClean(t *testing.T, r *Runner, clone, head, unreachable string) {
	t.Helper()
	ctx := context.Background()
	if got := gittest.Head(t, clone); got != head {
		t.Fatalf("clone HEAD = %s, want %s", got, head)
	}
	if ok, _ := r.HasObject(ctx, clone, unreachable); ok {
		t.Error("unreachable object leaked into the published export")
	}
	if out, err := gittest.GitOutput(clone, "config", "--get", "secret.value"); err == nil && strings.Contains(out, "DO_NOT_PUBLISH") {
		t.Error("local config leaked into the published export")
	}
	if out, err := gittest.GitOutput(clone, "rev-parse", "--git-path", "hooks/pre-commit"); err == nil {
		hookPath := strings.TrimSpace(out)
		if data, readErr := os.ReadFile(filepath.Join(clone, hookPath)); readErr == nil && strings.Contains(string(data), "PRIVATE_HOOK") {
			t.Error("source hook leaked into the published export")
		}
	}
	if out := gittest.Git(t, clone, "for-each-ref", "--format=%(refname)"); strings.Contains(out, "refs/notes") {
		t.Error("private ref namespace leaked into the published export")
	}
	if out := gittest.Git(t, clone, "tag", "-l", "v1"); strings.TrimSpace(out) != "v1" {
		t.Errorf("annotated tag missing from clone: %q", out)
	}
}

func TestReconcileRefsDeletesExtrasAndRejectsBadNames(t *testing.T) {
	r := newRunner(t)
	ctx := context.Background()
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	head := gittest.InitWorktree(t, work, "main")
	repo := openRepo(t, r, work)
	set, err := repo.PublicRefs(ctx)
	if err != nil {
		t.Fatalf("PublicRefs: %v", err)
	}
	bundlePath := filepath.Join(dir, "export.pack")
	packObjectsInto(t, r, repo.GitDir(), []string{"refs/heads/main"}, bundlePath)
	mirror := filepath.Join(dir, "mirror.git")
	if err := r.InitMirror(ctx, mirror); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	if err := r.IndexPack(ctx, mirror, bundlePath); err != nil {
		t.Fatalf("IndexPack: %v", err)
	}
	gittest.Git(t, mirror, "update-ref", "refs/heads/stale", head)
	gittest.Git(t, mirror, "update-ref", "refs/tags/v1", head)

	if err := r.ReconcileRefs(ctx, mirror, set.Head, set.Refs); err != nil {
		t.Fatalf("ReconcileRefs: %v", err)
	}
	current, err := r.CurrentRefs(ctx, mirror)
	if err != nil {
		t.Fatalf("CurrentRefs: %v", err)
	}
	if _, ok := current["refs/heads/stale"]; ok {
		t.Error("stale ref survived reconciliation")
	}
	if _, ok := current["refs/tags/v1"]; ok {
		t.Error("ref absent from the snapshot survived reconciliation")
	}
	if current["refs/heads/main"] != head {
		t.Errorf("main = %q, want %q", current["refs/heads/main"], head)
	}

	bad := map[string]string{"refs/heads/../evil": head}
	if err := r.ReconcileRefs(ctx, mirror, "refs/heads/main", bad); err == nil {
		t.Fatal("ReconcileRefs accepted a path-traversal ref name")
	}
	badHead := map[string]string{"refs/heads/main": head}
	if err := r.ReconcileRefs(ctx, mirror, "refs/heads/../evil", badHead); err == nil {
		t.Fatal("ReconcileRefs accepted a path-traversal head ref")
	}
}
