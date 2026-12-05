// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package logx

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

// EnvVerbose carries a selected verbosity into processes Git starts without CLI
// flags, notably git-remote-got. Explicit -v flags take precedence.
const EnvVerbose = "GOT_VERBOSE"

var (
	verbosity atomic.Int32
	explicit  atomic.Bool
)

// SetVerbosity selects 0 (error/warn), 1 (info), 2 (debug), or 3 (trace).
// Higher values are deliberately capped at trace.
func SetVerbosity(level int) {
	if level < 0 {
		level = 0
	}
	if level > 3 {
		level = 3
	}
	verbosity.Store(int32(level))
	explicit.Store(true)
}

// AddVerbosity applies one or more repeated verbose flags.
func AddVerbosity(count int) { SetVerbosity(Verbosity() + count) }

// ResetVerbosity restores environment-based selection. It is called once per
// CLI invocation and by tests; normal library users never need it.
func ResetVerbosity() {
	verbosity.Store(0)
	explicit.Store(false)
}

// Verbosity reports the selected application log level.
func Verbosity() int {
	if explicit.Load() {
		return int(verbosity.Load())
	}
	value := strings.ToLower(strings.TrimSpace(os.Getenv(EnvVerbose)))
	if level, err := strconv.Atoi(value); err == nil {
		return max(0, min(3, level))
	}
	switch value {
	case "info":
		return 1
	case "debug":
		return 2
	case "trace":
		return 3
	default:
		return 0
	}
}

// FlagArgs propagates the explicit level to a re-executed got process.
func FlagArgs() []string {
	if level := Verbosity(); level > 0 {
		return []string{"-" + strings.Repeat("v", level)}
	}
	return nil
}

// Environment propagates the level to Git remote-helper children.
func Environment() string { return EnvVerbose + "=" + strconv.Itoa(Verbosity()) }

// Infof reports a high-level activity such as dialing or starting a daemon.
func Infof(format string, args ...any) { logf(1, "INFO", format, args...) }

// Debugf reports protocol and lifecycle detail useful while diagnosing a fault.
func Debugf(format string, args ...any) { logf(2, "DEBUG", format, args...) }

// Tracef reports fine-grained operation detail. Callers must never pass secrets.
func Tracef(format string, args ...any) { logf(3, "TRACE", format, args...) }

func logf(level int, label, format string, args ...any) {
	if Verbosity() >= level {
		fmt.Fprintf(os.Stderr, label+" got: "+format+"\n", args...)
	}
}
