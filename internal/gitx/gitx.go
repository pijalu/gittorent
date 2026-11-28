// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gitx runs canonical Git as a subprocess: got's authoritative engine
// when a `git` binary is on PATH. Every command goes through this package with
// an argument array and no shell.
//
// Since M18 (plan.md §3.4) canonical git is no longer the only engine: when it
// is absent, internal/gitlocal answers the same gitops.Ops contract on go-git.
// Both engines satisfy gitops.Ops, which is what makes the transition invisible
// to the pipeline above them.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/refs"
)

// Runner is got's canonical-git engine: it implements the same contract the
// go-git backend implements, so callers never branch on which one they got.
var _ gitops.Ops = (*Runner)(nil)

// MinVersion is the oldest canonical Git this build supports.
const MinVersion = "2.40.0"

var (
	// ErrUnsupportedObjectFormat reports a non-SHA-1 repository.
	ErrUnsupportedObjectFormat = errors.New("unsupported git object format")
	// ErrEmptyRepository reports a repository with no published refs.
	ErrEmptyRepository = errors.New("repository has no refs in the published namespaces")
)

// Runner executes git commands.
type Runner struct {
	// Git is the git executable path.
	Git string
}

// New locates git and verifies that it is new enough.
func New(ctx context.Context) (*Runner, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("locate git executable: %w", err)
	}
	r := &Runner{Git: path}
	version, err := r.Version(ctx)
	if err != nil {
		return nil, err
	}
	if compareVersions(version, MinVersion) < 0 {
		return nil, fmt.Errorf("git %s is too old; got requires >= %s", version, MinVersion)
	}
	return r, nil
}

// Version returns the git version string, e.g. "2.56.1".
func (r *Runner) Version(ctx context.Context) (string, error) {
	out, err := r.Output(ctx, "", "version")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 3 || fields[0] != "git" {
		return "", fmt.Errorf("unexpected git version output %q", out)
	}
	return fields[2], nil
}

// repoLocatingEnv lists environment variables that redirect Git to a
// different repository than the one named on the command line. Git exports
// GIT_DIR to remote helpers, so without this filter a helper's git commands
// would silently operate on the clone target instead of the cache mirror.
var repoLocatingEnv = map[string]bool{
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_INDEX_FILE":                   true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_COMMON_DIR":                   true,
	"GIT_NAMESPACE":                    true,
	"GIT_PREFIX":                       true,
	"GIT_QUARANTINE_PATH":              true,
}

// Env returns the environment Git subprocesses should run with: the caller's
// environment minus anything that selects a repository implicitly.
func Env() []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if ok && repoLocatingEnv[name] {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
}

// Output runs git in dir and returns stdout.
func (r *Runner) Output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, r.Git, args...)
	cmd.Dir = dir
	cmd.Env = Env()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, &CommandError{Args: args, Dir: dir, Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return out, nil
}

// Run runs git in dir, discarding stdout, and returns any error.
func (r *Runner) Run(ctx context.Context, dir string, args ...string) error {
	_, err := r.Output(ctx, dir, args...)
	return err
}

// CommandError reports a failed git invocation with its stderr.
type CommandError struct {
	Args   []string
	Dir    string
	Stderr string
	Err    error
}

func (e *CommandError) Error() string {
	msg := fmt.Sprintf("git %s", strings.Join(e.Args, " "))
	if e.Dir != "" {
		msg += fmt.Sprintf(" (in %s)", e.Dir)
	}
	if e.Stderr != "" {
		msg += ": " + firstLine(e.Stderr)
	}
	return msg + ": " + e.Err.Error()
}

// Unwrap exposes the underlying process error.
func (e *CommandError) Unwrap() error { return e.Err }

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func compareVersions(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.TrimFunc(pa[i], func(r rune) bool { return r < '0' || r > '9' }))
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.TrimFunc(pb[i], func(r rune) bool { return r < '0' || r > '9' }))
		}
		if va != vb {
			if va < vb {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Repo is a discovered Git repository.
type Repo struct {
	Runner *Runner
	// gitDir is the absolute Git directory (the repository itself when bare).
	gitDir string
	bare   bool
}

// GitDir is the absolute Git directory (the repository itself when bare).
func (r *Repo) GitDir() string { return r.gitDir }

// Bare reports whether the repository has no worktree.
func (r *Repo) Bare() bool { return r.bare }

// Open discovers the repository containing path and rejects unsupported
// configurations.
func (r *Runner) Open(ctx context.Context, path string) (gitops.Repo, error) {
	if path == "" {
		path = "."
	}
	out, err := r.Output(ctx, path, "rev-parse", "--absolute-git-dir", "--is-bare-repository", "--show-object-format")
	if err != nil {
		return nil, fmt.Errorf("open repository at %s: %w", path, err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != 3 {
		return nil, fmt.Errorf("unexpected rev-parse output %q", out)
	}
	repo := &Repo{Runner: r, gitDir: strings.TrimSpace(lines[0]), bare: strings.TrimSpace(lines[1]) == "true"}
	if format := strings.TrimSpace(lines[2]); format != "sha1" {
		return nil, fmt.Errorf("%w: %q (got supports SHA-1 repositories only)", ErrUnsupportedObjectFormat, format)
	}
	return repo, nil
}

// RefSet is the published ref state of a repository.
type RefSet = gitops.RefSet

// PublicRefs reads refs inside the published namespaces and resolves HEAD to a
// published branch.
func (r *Repo) PublicRefs(ctx context.Context) (*RefSet, error) {
	out, err := r.Runner.Output(ctx, r.gitDir, "for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	set := &RefSet{Refs: make(map[string]string)}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		name, oid, ok := strings.Cut(line, "\x00")
		if !ok {
			return nil, fmt.Errorf("unexpected for-each-ref line %q", line)
		}
		if !refs.IsPublic(name) || !refs.ValidOID(oid) {
			continue
		}
		set.Refs[name] = oid
	}
	if len(set.Refs) == 0 {
		return nil, ErrEmptyRepository
	}
	set.Head, set.OID = r.resolveHead(ctx, set.Refs)
	return set, nil
}

// resolveHead returns the symbolic HEAD when it points at a published branch,
// otherwise the lexicographically first branch, falling back to any published
// ref so a tag-only repository still gets a head.
func (r *Repo) resolveHead(ctx context.Context, published map[string]string) (string, string) {
	if name, ok := r.symbolicHead(ctx); ok {
		if oid, found := published[name]; found {
			return name, oid
		}
	}
	name := firstRefName(published, refs.HeadsPrefix)
	if name == "" {
		name = firstRefName(published, "")
	}
	return name, published[name]
}

// symbolicHead reports the ref HEAD points at, if it is symbolic.
func (r *Repo) symbolicHead(ctx context.Context) (string, bool) {
	out, err := r.Runner.Output(ctx, r.gitDir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// firstRefName returns the lexicographically first ref name with the prefix.
func firstRefName(published map[string]string, prefix string) string {
	best := ""
	for name := range published {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if best == "" || name < best {
			best = name
		}
	}
	return best
}
