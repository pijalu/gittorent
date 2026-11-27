// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package version reports the build version of the got command line tools.
//
// The version is resolved from the most trustworthy source available, in order:
// the string stamped by the linker (-X .../internal/version.stamped=...), the
// module version embedded by `go install module@version`, and finally the
// Fallback for plain builds inside a source tree.
package version

import "runtime/debug"

// Fallback is reported when no version is stamped and the build carries no
// module version, e.g. a plain `go build` in a working copy.
const Fallback = "devel"

// stamped is set with `-ldflags "-X github.com/pijalu/gittorent/internal/version.stamped=v0.1.0"`.
// It is empty unless the linker sets it; the linker needs a package-level
// string variable, so this is the one piece of mutable state in the package and
// nothing else writes to it.
var stamped string

// String returns the build version: the linker stamp when present, else the
// module version recorded by the module proxy, else Fallback.
func String() string {
	if stamped != "" {
		return stamped
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return Fallback
}
