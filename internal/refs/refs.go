// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package refs validates Git ref names and object identifiers under the
// publication allowlist. It is deliberately syntactic: canonical Git
// (`git check-ref-format`) remains the authority on ref name validity.
package refs

import "strings"

const (
	// HeadsPrefix is the only branch namespace got publishes.
	HeadsPrefix = "refs/heads/"
	// TagsPrefix is the only tag namespace got publishes.
	TagsPrefix = "refs/tags/"
	// MaxNameLen mirrors Git's practical ref name limit.
	MaxNameLen = 255
	// MaxRefs bounds a single snapshot's ref set before allocation.
	MaxRefs = 4096
)

// IsPublic reports whether name is inside an allowlisted published namespace.
// Non-allowlisted namespaces (refs/notes, refs/pull, refs/remotes, ...) are
// never exported.
func IsPublic(name string) bool {
	if len(name) > MaxNameLen {
		return false
	}
	// Cheap syntactic rejections before canonical Git sees the name.
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.ContainsAny(name, " ~^:?*[\\") {
		return false
	}
	switch {
	case strings.HasPrefix(name, HeadsPrefix):
		return hasComponent(name[len(HeadsPrefix):])
	case strings.HasPrefix(name, TagsPrefix):
		return hasComponent(name[len(TagsPrefix):])
	}
	return false
}

func hasComponent(tail string) bool {
	return tail != "" && !strings.HasSuffix(tail, "/") && !strings.HasSuffix(tail, ".") &&
		!strings.HasPrefix(tail, "-")
}

// ValidOID reports whether s is a lowercase 40-character SHA-1 object ID.
func ValidOID(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isLowerHex(s[i]) {
			return false
		}
	}
	return true
}

// ValidSHA256 reports whether s is a lowercase 64-character hex digest.
func ValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isLowerHex(s[i]) {
			return false
		}
	}
	return true
}

func isLowerHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}
