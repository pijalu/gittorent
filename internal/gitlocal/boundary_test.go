// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// goGitModule is the only dependency the boundary rule names.
const goGitModule = "github.com/go-git/go-git/v6"

// TestGoGitStaysBehindTheBoundary enforces plan.md §3.4 the way a rule that
// matters has to be enforced: by failing the build, not by being remembered.
// Local repository work goes through this package; pack assembly, pack indexing,
// integrity checking and the wire protocol stay on canonical git, so no other
// package may import go-git — including the ones that publish or verify bytes.
func TestGoGitStaysBehindTheBoundary(t *testing.T) {
	root := filepath.Join("..", "..")
	imports := importsByDir(t, root)

	found := false
	for dir, modules := range imports {
		files, ok := modules[goGitModule]
		if !ok {
			continue
		}
		found = true
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatalf("rel %s: %v", dir, err)
		}
		if filepath.ToSlash(rel) != "internal/gitlocal" {
			t.Fatalf("%s imports %s (%v); the backend must stay behind internal/gitlocal", rel, goGitModule, files)
		}
	}
	if !found {
		t.Fatalf("no package imports %s; the go-git backend is the point of the rule", goGitModule)
	}

	// The other half of the rule: canonical git is still what runs. internal/gitx
	// must reach real git through os/exec, and it must not have drifted onto the
	// go-git backend for pack/index/fsck/upload-pack work.
	gitx := imports[filepath.Join(root, "internal", "gitx")]
	if len(gitx) == 0 {
		t.Fatalf("the walk found no imports for internal/gitx")
	}
	if _, ok := gitx["os/exec"]; !ok {
		t.Fatalf("internal/gitx no longer imports os/exec: canonical git is no longer the runner")
	}
	if mods, ok := gitx[goGitModule]; ok {
		t.Fatalf("internal/gitx imports %s; pack/index/fsck/upload-pack stay on canonical git", mods)
	}
}

// importsByDir maps a directory to the modules the Go files in it import.
// Non-Go directories and provenance-only trees are skipped: research/ holds a
// read-only snapshot of go-git itself.
func importsByDir(t *testing.T, root string) map[string]map[string][]string {
	t.Helper()
	out := make(map[string]map[string][]string)
	fset := token.NewFileSet()

	walk := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skipped(d) {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		return recordImports(fset, out, path)
	}
	if err := filepath.WalkDir(root, walk); err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

func skipped(d fs.DirEntry) bool {
	if !d.IsDir() {
		return false
	}
	switch d.Name() {
	case ".git", "research", "vendor", "testdata", "node_modules":
		return true
	}
	return false
}

// recordImports adds one file's imports to out, keyed by module path and then
// by importing file, so a failure names the offending file.
func recordImports(fset *token.FileSet, out map[string]map[string][]string, path string) error {
	file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if out[dir] == nil {
		out[dir] = make(map[string][]string)
	}
	for _, spec := range file.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return err
		}
		out[dir][imp] = append(out[dir][imp], filepath.Base(path))
	}
	return nil
}
