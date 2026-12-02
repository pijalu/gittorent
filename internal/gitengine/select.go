// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package gitengine picks the engine that answers got's Git operations.
//
// Canonical `git` stays the authoritative path whenever it is usable: its bytes
// are the reference implementation's, and interop tests compare against it. When
// no `git` binary is on PATH — or the one that is there is older than got's
// minimum — got falls back to the go-git backend, so init, publish, resolve and
// clone keep working on a machine that has never installed Git.
//
// Nothing above this package branches on which engine it got: both satisfy
// gitops.Ops.
package gitengine

import (
	"context"
	"fmt"

	"github.com/pijalu/gittorent/internal/gitlocal"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/gitx"
)

// Engine is a gitops.Ops plus the name of the implementation behind it.
type Engine struct {
	gitops.Ops
	// Name is "git" for the canonical runner and "go-git" for the built-in
	// backend. It is what the CLI reports, never what the pipeline decides on.
	Name string
	// FallbackReason explains why canonical git was not used, when it was not.
	FallbackReason error
}

// Open selects an engine: canonical git when it is present and new enough,
// otherwise the built-in go-git backend.
func Open(ctx context.Context) (*Engine, error) {
	runner, err := gitx.New(ctx)
	if err == nil {
		return &Engine{Ops: runner, Name: "git"}, nil
	}
	backend := gitlocal.NewBackend()
	if backend == nil {
		return nil, fmt.Errorf("no git engine available: %w", err)
	}
	return &Engine{Ops: backend, Name: "go-git", FallbackReason: err}, nil
}

// Canonical reports whether canonical git is the engine in use.
func (e *Engine) Canonical() bool { return e.Name == "git" }

// ExecEnv is the environment for spawning canonical Git directly: the
// caller's repo-locating variables are stripped so explicit GIT_DIR-style
// values are authoritative, and interactive prompts are disabled. It exists
// for the receive-pack plumbing, which must drive canonical git's own wire
// tools (plan/daemon.md §12.3) rather than reimplement them.
func ExecEnv() []string { return gitx.Env() }
