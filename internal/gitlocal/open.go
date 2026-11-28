// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/go-git/go-git/v6"
	formatcfg "github.com/go-git/go-git/v6/plumbing/format/config"
)

// The three repository shapes got refuses, as sentinels so callers can tell them
// apart from a missing repository. Each refusal names the remedy, because a user
// who hits one needs to know what to do next, not just what is wrong.
var (
	// ErrSHA256 reports a repository using the SHA-256 object format.
	ErrSHA256 = errors.New("SHA-256 repositories are not supported")
	// ErrAlternates reports a repository whose objects are shared with another
	// repository through objects/info/alternates.
	ErrAlternates = errors.New("repositories with alternates are not supported")
	// ErrShallow reports a shallow (truncated) history.
	ErrShallow = errors.New("shallow repositories are not supported")
)

// openOptions lets Open walk up from a subdirectory and stay quiet about the
// guards it has already applied to an inner path.
type openOptions struct {
	// Detect walks up towards the filesystem root looking for a repository, the
	// way every canonical git command does from a subdirectory.
	Detect bool
}

// Open opens the repository at path or, when path is a subdirectory of one, the
// repository that contains it. Bare and worktree repositories both open.
//
// It refuses, loudly and by name, the three shapes got cannot serve: SHA-256
// object format, alternates, and shallow history (plan.md §6).
func Open(path string) (*Repo, error) {
	return open(path, openOptions{Detect: true})
}

// OpenExact opens the repository rooted exactly at path, without walking up. It
// is what a caller that has already resolved a git dir wants.
func OpenExact(path string) (*Repo, error) {
	return open(path, openOptions{})
}

// open is the one place a repository is opened, so the guards cannot be skipped
// by a second entry point.
func open(path string, opts openOptions) (*Repo, error) {
	if err := refuseUnsupported(path); err != nil {
		return nil, err
	}
	// go-git's upward search only knows the worktree layout, so a bare repository
	// — which is its own git dir — has to be opened exactly.
	detect := opts.Detect && !isBareRepositoryDir(path)
	repo, err := git.PlainOpenWithOptions(path, &git.PlainOpenOptions{DetectDotGit: detect})
	if errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, fmt.Errorf("%w at %s: run 'got init' there, or pass the path to a repository", ErrNotARepository, path)
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Repo{repo: repo, path: repoRoot(path)}, nil
}

// repoRoot resolves the directory the repository is rooted at, which is the
// worktree for a repository with one and the git dir for a bare repository. That
// keeps Path() — and every path this package stats — correct when the repository
// was found by walking up from a subdirectory.
func repoRoot(path string) string {
	if _, root, found := findRepo(path); found && root != "" {
		return root
	}
	return path
}

// isBareRepositoryDir reports whether path itself is a bare repository.
func isBareRepositoryDir(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	return isBareLayout(abs)
}

// refuseUnsupported inspects the git directory found at or above path and fails
// on the shapes §6 puts out of scope. It runs before go-git opens anything, so
// the message is got's, not a transport or object-layer error from underneath.
func refuseUnsupported(path string) error {
	gitDir, found := findGitDir(path)
	if !found {
		return nil // let the open report the missing repository
	}
	if err := refuseSHA256(gitDir); err != nil {
		return err
	}
	if exists(filepath.Join(gitDir, "objects", "info", "alternates")) {
		return fmt.Errorf("%w: %s shares its object store; copy it with 'git clone --no-local %s <dir>' instead", ErrAlternates, gitDir, path)
	}
	if exists(filepath.Join(gitDir, "shallow")) {
		return fmt.Errorf("%w: %s has a truncated history; run 'git fetch --unshallow' first", ErrShallow, gitDir)
	}
	return nil
}

// refuseSHA256 reads extensions.objectformat from the repository config. The
// value is "sha256" when the repository uses it; anything else, including an
// absent extension, is the SHA-1 format got supports.
func refuseSHA256(gitDir string) error {
	cfg := formatcfg.New()
	file, err := os.Open(filepath.Join(gitDir, "config"))
	if err != nil {
		return nil // no config yet: a fresh repository, nothing to refuse
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	if err != nil {
		return fmt.Errorf("read config of %s: %w", gitDir, err)
	}
	if err := formatcfg.NewDecoder(bytes.NewReader(content)).Decode(cfg); err != nil {
		return fmt.Errorf("parse config of %s: %w", gitDir, err)
	}
	if objectFormat(cfg) != formatcfg.SHA256 {
		return nil
	}
	return fmt.Errorf("%w: %s declares extensions.objectformat = sha256", ErrSHA256, gitDir)
}

// objectFormat reads extensions.objectformat from a parsed repository config.
func objectFormat(cfg *formatcfg.Config) formatcfg.ObjectFormat {
	return formatcfg.ObjectFormat(cfg.Section("extensions").Option("objectformat"))
}

// findGitDir returns the git directory for path, looking at path and then at each
// ancestor: a .git directory, a .git file (worktree or submodule), or path itself
// when it is a bare repository.
func findGitDir(path string) (string, bool) {
	gitDir, _, found := findRepo(path)
	return gitDir, found
}

// findRepo resolves both the git directory of path — looking at path and then at
// each ancestor — and the directory the repository is rooted at: the worktree for
// a repository with one, the git dir for a bare repository. A subdirectory of a
// worktree therefore resolves to the same pair a canonical git command would.
func findRepo(path string) (gitDir, root string, found bool) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", "", false
	}
	for {
		if gitDir, root, ok := repoAt(dir); ok {
			return gitDir, root, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

// repoAt resolves one directory to its git dir and its repository root, following
// a .git file ("gitdir: <path>") as canonical git does.
func repoAt(dir string) (gitDir, root string, found bool) {
	dotGit := filepath.Join(dir, ".git")
	if info, err := os.Stat(dotGit); err == nil {
		if info.IsDir() {
			return dotGit, dir, true
		}
		if target, ok := readGitDirFile(dotGit); ok {
			return target, dir, true
		}
		return "", "", false
	}
	if isBareLayout(dir) {
		return dir, dir, true
	}
	return "", "", false
}

// readGitDirFile follows a .git file to the git directory it names.
func readGitDirFile(path string) (string, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	const prefix = "gitdir: "
	line := string(content)
	if len(line) < len(prefix) || line[:len(prefix)] != prefix {
		return "", false
	}
	target := trimTrailingNewline(line[len(prefix):])
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), true
}

// isBareLayout reports whether dir holds a repository with no worktree: a HEAD
// file next to an objects directory.
func isBareLayout(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) && exists(filepath.Join(dir, "objects"))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func trimTrailingNewline(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
