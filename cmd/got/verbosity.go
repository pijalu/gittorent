// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"strconv"
	"strings"

	"github.com/pijalu/got/internal/logx"
)

// verbosityFlag makes each occurrence additive: -v --verbose -vv is trace.
type verbosityFlag int

func (v verbosityFlag) String() string   { return "false" }
func (v verbosityFlag) IsBoolFlag() bool { return true }
func (v verbosityFlag) Set(value string) error {
	enabled, err := strconv.ParseBool(value)
	if err == nil && enabled {
		logx.AddVerbosity(int(v))
	}
	return err
}

func registerVerbosityFlags(fs *flag.FlagSet) {
	fs.Var(verbosityFlag(1), "v", "enable informational logs (repeat for debug and trace)")
	fs.Var(verbosityFlag(2), "vv", "enable debug logs")
	fs.Var(verbosityFlag(3), "vvv", "enable trace logs")
	fs.Var(verbosityFlag(1), "verbose", "enable informational logs (repeat for debug and trace)")
}

// consumeLeadingVerbosity handles global flags before a command or daemon
// subcommand. Command flag sets handle the conventional trailing form.
func consumeLeadingVerbosity(args []string) []string {
	for len(args) > 0 {
		count, ok := leadingVerbosity(args[0])
		if !ok {
			break
		}
		logx.AddVerbosity(count)
		args = args[1:]
	}
	return args
}

func leadingVerbosity(arg string) (int, bool) {
	if arg == "--verbose" {
		return 1, true
	}
	if strings.HasPrefix(arg, "--verbose=") {
		enabled, err := strconv.ParseBool(strings.TrimPrefix(arg, "--verbose="))
		return 1, err == nil && enabled
	}
	if len(arg) >= 2 && arg[0] == '-' && arg[1] == 'v' && !strings.HasPrefix(arg, "--") {
		for _, char := range arg[1:] {
			if char != 'v' {
				return 0, false
			}
		}
		return len(arg) - 1, true
	}
	return 0, false
}
