// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/got/internal/gittest"
)

func TestCommitReadsGlobalGitConfig(t *testing.T) {
	repo := newGlobalIdentityRepo(t)
	home := os.Getenv("HOME")
	writeIdentityConfig(t, filepath.Join(home, ".gitconfig"), "Global User", "global@example.com")
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if found, err := exec.LookPath("git"); err == nil {
		t.Fatalf("git is still reachable at %s; the test would not prove the Git-free path", found)
	}
	writeWorktreeFile(t, repo.Path(), "README.md", "global identity\n")
	if err := repo.Add("README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Commit("commit with global identity", CommitOptions{}); err != nil {
		t.Fatalf("commit with only ~/.gitconfig identity: %v", err)
	}
	if err := repo.CreateTag("v1", "global tag"); err != nil {
		t.Fatalf("annotated tag with global identity: %v", err)
	}

	// Canonical Git judges the objects only after the Git-free writes finish.
	t.Setenv("PATH", path)
	author := strings.TrimSpace(gittest.Git(t, repo.Path(), "log", "-1", "--pretty=%an <%ae>"))
	if author != "Global User <global@example.com>" {
		t.Fatalf("author = %q, want global Git identity", author)
	}
	tagger := strings.TrimSpace(gittest.Git(t, repo.Path(), "for-each-ref", "refs/tags/v1", "--format=%(taggername) %(taggeremail)"))
	if tagger != "Global User <global@example.com>" {
		t.Fatalf("tagger = %q, want global Git identity", tagger)
	}
	gittest.Git(t, repo.Path(), "fsck", "--strict", "--no-dangling")
}

type identityPrecedenceCase struct {
	name                  string
	homeName, homeEmail   string
	xdgName, xdgEmail     string
	localName, localEmail string
	envName, envEmail     string
	want                  string
}

func TestIdentityPrecedenceMatchesCanonicalGit(t *testing.T) {
	tests := []identityPrecedenceCase{
		{name: "XDG only", xdgName: "XDG Name", xdgEmail: "xdg@example.com", want: "XDG Name <xdg@example.com>"},
		{name: "home overrides XDG per key", homeName: "Home Name", xdgName: "XDG Name", xdgEmail: "xdg@example.com", want: "Home Name <xdg@example.com>"},
		{name: "local overrides global per key", homeName: "Home Name", homeEmail: "home@example.com", localName: "Local Name", want: "Local Name <home@example.com>"},
		{name: "author environment overrides local per key", homeName: "Home Name", homeEmail: "home@example.com", localName: "Local Name", localEmail: "local@example.com", envName: "Env Name", want: "Env Name <local@example.com>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { testIdentityPrecedence(t, tc) })
	}
}

func testIdentityPrecedence(t *testing.T, tc identityPrecedenceCase) {
	t.Helper()
	repo := newGlobalIdentityRepo(t)
	home := os.Getenv("HOME")
	writeIdentityConfig(t, filepath.Join(home, ".gitconfig"), tc.homeName, tc.homeEmail)
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	writeIdentityConfig(t, filepath.Join(xdg, "git", "config"), tc.xdgName, tc.xdgEmail)
	setPartialLocalIdentity(t, repo, tc.localName, tc.localEmail)
	if tc.envName != "" {
		t.Setenv("GIT_AUTHOR_NAME", tc.envName)
	}
	if tc.envEmail != "" {
		t.Setenv("GIT_AUTHOR_EMAIL", tc.envEmail)
	}

	sig, err := repo.signature(nil, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("resolve identity: %v", err)
	}
	got := sig.Name + " <" + sig.Email + ">"
	if got != tc.want {
		t.Fatalf("identity = %q, want %q", got, tc.want)
	}
	if canonical := canonicalAuthorIdentity(t, repo.Path()); !strings.HasPrefix(canonical, tc.want+" ") {
		t.Fatalf("canonical Git identity = %q, want prefix %q", canonical, tc.want)
	}
}

func TestGitConfigGlobalReplacesOtherGlobalFiles(t *testing.T) {
	repo := newGlobalIdentityRepo(t)
	home := os.Getenv("HOME")
	writeIdentityConfig(t, filepath.Join(home, ".gitconfig"), "Ignored Home", "ignored@example.com")
	custom := filepath.Join(home, "custom.gitconfig")
	writeIdentityConfig(t, custom, "Custom User", "custom@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", custom)
	sig, err := repo.signature(nil, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if got := sig.Name + " <" + sig.Email + ">"; got != "Custom User <custom@example.com>" {
		t.Fatalf("identity = %q, want custom global config", got)
	}

	for _, disabled := range []string{os.DevNull, ""} {
		t.Setenv("GIT_CONFIG_GLOBAL", disabled)
		if _, err := repo.signature(nil, time.Time{}); err == nil {
			t.Fatalf("GIT_CONFIG_GLOBAL=%q still read ~/.gitconfig", disabled)
		}
	}
}

func TestMergeReadsGlobalGitConfig(t *testing.T) {
	repo := newGlobalOperationRepo(t)
	divergeFork(t, repo)
	if _, err := repo.Merge("feature"); err != nil {
		t.Fatalf("merge with global identity: %v", err)
	}
	requireGlobalIdentityAtHead(t, repo, "merge")
}

func TestRebaseReadsGlobalGitConfig(t *testing.T) {
	repo := newGlobalOperationRepo(t)
	divergeForkNamed(t, repo)
	if _, err := repo.Rebase("refs/remotes/origin/main"); err != nil {
		t.Fatalf("rebase with global identity: %v", err)
	}
	requireGlobalIdentityAtHead(t, repo, "rebase")
}

func newGlobalOperationRepo(t *testing.T) *Repo {
	t.Helper()
	repo := newGlobalIdentityRepo(t)
	writeIdentityConfig(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "Global User", "global@example.com")
	return repo
}

func requireGlobalIdentityAtHead(t *testing.T, repo *Repo, operation string) {
	t.Helper()
	for _, format := range []string{"%an <%ae>", "%cn <%ce>"} {
		identity := strings.TrimSpace(gittest.Git(t, repo.Path(), "log", "-1", "--pretty="+format))
		if identity != "Global User <global@example.com>" {
			t.Fatalf("%s identity (%s) = %q, want global Git identity", operation, format, identity)
		}
	}
	gittest.Git(t, repo.Path(), "fsck", "--strict", "--no-dangling")
}

func isolateIdentityEnvironment(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, key := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		unsetTestEnv(t, key)
	}
}

func newGlobalIdentityRepo(t *testing.T) *Repo {
	t.Helper()
	repo := newBareIdentityRepo(t)
	unsetTestEnv(t, "GIT_CONFIG_GLOBAL")
	unsetTestEnv(t, "XDG_CONFIG_HOME")
	return repo
}

func unsetTestEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

func writeIdentityConfig(t *testing.T, path, name, email string) {
	t.Helper()
	if name == "" && email == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "[user]\n"
	if name != "" {
		content += "\tname = " + name + "\n"
	}
	if email != "" {
		content += "\temail = " + email + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setPartialLocalIdentity(t *testing.T, repo *Repo, name, email string) {
	t.Helper()
	cfg, err := repo.repo.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.User.Name = name
	cfg.User.Email = email
	if err := repo.repo.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
}

func canonicalAuthorIdentity(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "var", "GIT_AUTHOR_IDENT")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git var GIT_AUTHOR_IDENT: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}
