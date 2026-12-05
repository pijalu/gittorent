// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package logx decides how much of the torrent libraries' own logging reaches the
// user's terminal.
//
// The libraries narrate their internals: piece completion bookkeeping, peer
// bookkeeping, benign per-node DHT races. Some of those arrive at WARNING level on
// runs that succeed, so leaving the default logger in place makes a healthy clone
// look like a broken one — and teaches the reader to ignore stderr, which is exactly
// where real failures appear.
//
// The rule is therefore: got reports its own decisions, and the libraries below it
// stay silent unless the user asks. One environment variable turns them back on, so
// a bug report can include what the library thought.
package logx

import (
	"log/slog"
	"os"
	"strings"

	"github.com/anacrolix/log"
)

// EnvDebug is the switch that restores library logging. Any truthy value keeps the
// libraries' default verbosity, which is what a maintainer needs in a bug report.
const EnvDebug = "GOT_DEBUG"

// Enabled reports whether the user asked for library logging.
func Enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvDebug))) {
	case "1", "on", "true", "yes", "debug":
		return true
	default:
		return false
	}
}

// Level is the minimum level the libraries may report at.
//
// Error when quiet, Debug when the user asked for detail. Exported so the policy has one
// value that can be asserted without inspecting an opaque logger value.
func Level() log.Level {
	if Verbosity() >= 2 || (Verbosity() == 0 && Enabled()) {
		return log.Debug
	}
	if Verbosity() == 1 {
		return log.Info
	}
	return log.Error
}

// Logger returns the logger to install in a library client or server.
//
// With GOT_DEBUG set it is the process default, so upstream detail is preserved. Without
// it, only errors pass: a message the library classifies as an error means a transfer or
// a lookup failed, and that is worth showing next to got's own diagnostic.
func Logger() log.Logger {
	return log.Default.WithFilterLevel(Level())
}

// Slogger is the same policy for the torrent client, whose configuration takes an
// slog.Logger: library records go to stderr only at the level Level allows.
func Slogger() *slog.Logger {
	level := slog.LevelError
	switch Verbosity() {
	case 1:
		level = slog.LevelInfo
	case 2:
		level = slog.LevelDebug
	case 3:
		level = slog.LevelDebug - 4
	default:
		if Enabled() {
			level = slog.LevelDebug
		}
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}
