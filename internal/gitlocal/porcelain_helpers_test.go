// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// newGoGitRepo creates a worktree repository with a configured identity, so a
// commit needs nothing else to succeed.
func newGoGitRepo(t *testing.T) *Repo {
	t.Helper()
	repo, err := Init(filepath.Join(t.TempDir(), "repo"), InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := repo.SetIdentity("got test", "test@example.com"); err != nil {
		t.Fatalf("set identity: %v", err)
	}
	return repo
}

// newBareIdentityRepo is newGoGitRepo without an identity or an inherited one:
// the environment variables a developer may have exported are cleared.
func newBareIdentityRepo(t *testing.T) *Repo {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "")
	t.Setenv("GIT_AUTHOR_EMAIL", "")
	repo, err := Init(filepath.Join(t.TempDir(), "repo"), InitOptions{DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	return repo
}

func writeWorktreeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// gitStatusPorcelain returns `git status --porcelain` as sorted lines.
func gitStatusPorcelain(t *testing.T, dir string) []string {
	t.Helper()
	out := gittest.Git(t, dir, "--no-optional-locks", "status", "--porcelain")
	lines := make([]string, 0, 8)
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	sort.Strings(lines)
	return lines
}

func requireCleanInGit(t *testing.T, dir string) {
	t.Helper()
	if lines := gitStatusPorcelain(t, dir); len(lines) != 0 {
		t.Fatalf("git status --porcelain = %q, want a clean worktree", lines)
	}
}

// requireStatuses asserts Status reports exactly want, code and path.
func requireStatuses(t *testing.T, repo *Repo, want ...string) {
	t.Helper()
	got, err := repo.Status()
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

func requireBranchNames(t *testing.T, repo *Repo, want ...string) {
	t.Helper()
	branches, err := repo.Branches()
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	names := make([]string, len(branches))
	for i, branch := range branches {
		names[i] = branch.Name
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("branches = %q, want %q", names, want)
	}
}

// requireCurrentOnly asserts exactly one branch is marked current, and which.
func requireCurrentOnly(t *testing.T, repo *Repo, want string) {
	t.Helper()
	branches, err := repo.Branches()
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	current := ""
	for _, branch := range branches {
		if branch.Current {
			if current != "" {
				t.Fatalf("more than one current branch: %+v", branches)
			}
			current = branch.Name
		}
	}
	if current != want {
		t.Fatalf("current branch = %q, want %q", current, want)
	}
}

func requireTagType(t *testing.T, dir, name, want string) {
	t.Helper()
	if got := strings.TrimSpace(gittest.Git(t, dir, "cat-file", "-t", name)); got != want {
		t.Fatalf("git cat-file -t %s = %q, want %q", name, got, want)
	}
}

// requireTags asserts the three tags go-git and canonical git share, by name and
// annotation state.
func requireTags(t *testing.T, tags []Tag) {
	t.Helper()
	names := make([]string, len(tags))
	for i, tag := range tags {
		names[i] = tag.Name
	}
	if want := []string{"light", "v1", "v2"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("tags = %q, want %q", names, want)
	}
	if !tags[1].Annotated || !tags[2].Annotated || tags[0].Annotated {
		t.Fatalf("tags = %+v, want v1 and v2 annotated and light lightweight", tags)
	}
}

// requireTag returns the tag with the given name, failing when it is absent.
func requireTag(t *testing.T, tags []Tag, name string) Tag {
	t.Helper()
	for _, tag := range tags {
		if tag.Name == name {
			return tag
		}
	}
	t.Fatalf("tags %+v do not include %q", tags, name)
	return Tag{}
}

// requirePatchReproducesTree applies patch to the base revision of a throwaway
// canonical clone and asserts the resulting tree hash. A tree is content-
// addressed, so an equal hash means every byte of the change round-tripped.
func requirePatchReproducesTree(t *testing.T, sourceDir, baseRev, patch, wantTree string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "apply")
	gittest.Clone(t, sourceDir, dir)
	resetToBase(t, dir, baseRev)
	applyPatch(t, dir, patch)
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "apply", "--allow-empty")
	if got := strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD^{tree}")); got != wantTree {
		t.Fatalf("applied patch produced tree %s, want %s\n%s", got, wantTree, patch)
	}
	gittest.Git(t, dir, "fsck", "--strict")
}

// resetToBase empties the worktree and index of the clone when the patch starts
// from nothing, and otherwise checks out the revision the patch expects.
func resetToBase(t *testing.T, dir, baseRev string) {
	t.Helper()
	if baseRev != "" {
		gittest.Git(t, dir, "checkout", "-q", baseRev)
		return
	}
	gittest.Git(t, dir, "checkout", "-q", "--orphan", "empty-base")
	gittest.Git(t, dir, "rm", "-rfq", ".")
}

// applyPatch feeds patch to canonical `git apply` from stdin.
func applyPatch(t *testing.T, dir, patch string) {
	t.Helper()
	cmd := gittest.Command(t, dir, "apply", "--index", "-")
	cmd.Stdin = strings.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s\npatch:\n%s", err, out, patch)
	}
}
