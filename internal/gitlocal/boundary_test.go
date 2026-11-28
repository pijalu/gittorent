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

// modulePath is got's own module path, used to spot imports of one engine by the
// packages that are supposed to go through the engine selector.
const modulePath = "github.com/pijalu/gittorent"

// TestGoGitStaysBehindTheBoundary enforces plan.md §3.4 (as amended by M18) the
// way a rule that matters has to be enforced: by failing the build, not by
// being remembered. Every Git operation got needs is one engine or the other
// behind the gitops.Ops contract; go-git is reachable only through this package,
// and canonical git only through internal/gitx. Nothing above the two engines
// may import either one directly — they go through internal/gitengine, so one
// place decides which engine answers.
func TestGoGitStaysBehindTheBoundary(t *testing.T) {
	root := filepath.Join("..", "..")
	imports := importsByDir(t, root)

	requireGoGitOnlyInBackend(t, root, imports)
	requireCanonicalGitStillRuns(t, imports, root)
	requireOneEngineSelector(t, root, imports)
}

// requireGoGitOnlyInBackend allows go-git imports in one package only.
func requireGoGitOnlyInBackend(t *testing.T, root string, imports map[string]map[string][]string) {
	t.Helper()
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
}

// requireCanonicalGitStillRuns keeps internal/gitx on real git: it must reach the
// binary through os/exec and must not have drifted onto go-git.
func requireCanonicalGitStillRuns(t *testing.T, imports map[string]map[string][]string, root string) {
	t.Helper()
	gitx := imports[filepath.Join(root, "internal", "gitx")]
	if len(gitx) == 0 {
		t.Fatalf("the walk found no imports for internal/gitx")
	}
	if _, ok := gitx["os/exec"]; !ok {
		t.Fatalf("internal/gitx no longer imports os/exec: canonical git is no longer the runner")
	}
	if mods, ok := gitx[goGitModule]; ok {
		t.Fatalf("internal/gitx imports %s; canonical git must not be answered by go-git", mods)
	}
}

// requireOneEngineSelector is the M18 half: the two engines are interchangeable,
// so no package above them may name one. internal/gitengine is the only chooser,
// and test files may reach an engine directly to author a fixture.
func requireOneEngineSelector(t *testing.T, root string, imports map[string]map[string][]string) {
	t.Helper()
	for dir, modules := range imports {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatalf("rel %s: %v", dir, err)
		}
		slash := filepath.ToSlash(rel)
		if namesAnEngine(slash) {
			continue
		}
		for _, engine := range []string{"internal/gitx", "internal/gitlocal"} {
			mods := productionFiles(modules[modulePath+"/"+engine])
			if len(mods) == 0 {
				continue
			}
			t.Fatalf("%s imports %s (%v); the pipeline must go through internal/gitengine, "+
				"or got grows a hard git dependency again", slash, engine, mods)
		}
	}
}

// namesAnEngine reports whether the package is allowed to name an engine.
func namesAnEngine(slash string) bool {
	switch slash {
	case "cmd/got":
		return true // the CLI reports which engine answered
	case "internal/helper":
		return true // the remote helper is upload-pack's client, canonical by definition
	case "internal/gitengine":
		return true // this is the one package allowed to name both engines
	}
	return false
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

// productionFiles filters out _test.go files: tests may reach an engine
// directly to author a fixture, only shipped code may not.
func productionFiles(files []string) []string {
	var out []string
	for _, name := range files {
		if !strings.HasSuffix(name, "_test.go") {
			out = append(out, name)
		}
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
