// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gitx"
)

// The receive-pack phases drive Git with a quarantine environment: object
// reads resolve quarantine-first through the live database, and every
// invocation stays scoped to one push (§12.3 step 3). gitx.Env filters the
// caller's repo-locating variables, so the values set here are authoritative.

// gitxEnv is the plain (non-quarantined) Git environment.
func gitxEnv() []string { return gitx.Env() }

// quarantineEnv extends gitxEnv with the session's quarantine object
// directory and the live database as its alternate.
func quarantineEnv(sess *pushSession) []string {
	env := gitxEnv()
	if sess.quarantine == "" {
		return env
	}
	return append(env,
		"GIT_OBJECT_DIRECTORY="+sess.quarantine,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(sess.gitDir, "objects"),
	)
}

// gitBinary returns the canonical git executable, or an error when the
// engine fell back to go-git: the receive-pack phases need Git's own
// quarantine, index-pack, and ref-transaction machinery (§12.3).
func gitBinary(runner *gitengine.Engine) (string, error) {
	if runner.Canonical() {
		return gitPath, nil
	}
	return "", fmt.Errorf("receive-pack requires canonical git; this host has only the built-in engine")
}

// gitPath is the located git executable, resolved lazily once per process.
var gitPath = locateGit()

func locateGit() string {
	path, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	return path
}

// runGitEnv runs git with args in dir under env, returning stdout.
func runGitEnv(runner *gitengine.Engine, dir string, env []string, args ...string) (string, error) {
	git, err := gitBinary(runner)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(git, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("%s", msg)
	}
	return stdout.String(), nil
}

// runGitEnvStdin runs git feeding stdin, returning stdout.
func runGitEnvStdin(runner *gitengine.Engine, dir string, env []string, input string, args ...string) (string, error) {
	git, err := gitBinary(runner)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(git, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("%s", msg)
	}
	return stdout.String(), nil
}

// currentRefsEnv lists the published refs of gitDir under env.
func currentRefsEnv(runner *gitengine.Engine, gitDir string, env []string) (map[string]string, error) {
	out, err := runGitEnv(runner, gitDir, env,
		"for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		name, oid, ok := strings.Cut(line, "\x00")
		if !ok {
			return nil, fmt.Errorf("unexpected for-each-ref line %q", line)
		}
		refs[name] = oid
	}
	return refs, nil
}

// isAncestorEnv reports whether ancestor is contained in descendant under env.
func isAncestorEnv(runner *gitengine.Engine, gitDir string, env []string, ancestor, descendant string) (bool, error) {
	_, err := runGitEnv(runner, gitDir, env, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	// merge-base --is-ancestor signals false with exit code 1 and no output;
	// anything else is a real failure.
	if strings.Contains(err.Error(), "exit status 1") {
		return false, nil
	}
	return false, err
}

// wireRefSet converts a head plus refs into the pipeline's RefSet value.
func wireRefSet(head string, refs map[string]string) *gitops.RefSet {
	return &gitops.RefSet{Head: head, OID: refs[head], Refs: refs}
}

// nowFunc returns the daemon's publication timestamp hook (pinned by tests).
func (s *server) nowFunc() func() time.Time {
	s.nowMu.Lock()
	defer s.nowMu.Unlock()
	if s.now != nil {
		return s.now
	}
	return time.Now
}

// setNowFunc pins the publication timestamp for tests.
func (s *server) setNowFunc(now func() time.Time) {
	s.nowMu.Lock()
	s.now = now
	s.nowMu.Unlock()
}
