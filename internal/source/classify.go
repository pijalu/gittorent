// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source

import (
	"fmt"
	"os"

	"github.com/pijalu/gittorent/internal/identity"
)

// This file owns the two predicates every locator router needs, so the
// command-line lifting, the remote helper and RepositoryOf cannot drift apart on
// what counts as a repository ID and what counts as a file.
//
// The order they are consulted in is fixed and deliberate: the disk wins over
// prefix routing. A pointer document saved as `got1pub.json` is a pointer
// document, not a repository ID, and a locator that is neither a file nor a
// well-formed ID is refused with the shape it should have had instead of being
// searched for on the DHT.

// IsRepoID reports whether a locator is a well-formed repository ID: the `got1`
// prefix followed by the base32 encoding of an Ed25519 public key. A string that
// merely starts with `got1` is not one — that prefix alone is how a file name
// like `got1pub.json` used to be routed to the DHT.
func IsRepoID(s string) bool {
	_, err := identity.ParseRepoID(s)
	return err == nil
}

// NamesFile reports whether a locator names an existing regular file (a symlink
// to one counts). Directories do not: a directory named like a repository ID
// must not stop the ID from resolving through the DHT.
func NamesFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// RepoIDError refuses a `got1…` locator that is neither a well-formed repository
// ID nor an existing file. It states the expected shape and the forms that
// remain, so a typo fails here instead of starting a DHT search for a key that
// cannot exist.
func RepoIDError(target string) error {
	_, err := identity.ParseRepoID(target)
	return fmt.Errorf("locator %q is not a repository id (%w) and names no file: "+
		"give a pointer file, a magnet link, a packed link, a torrent file "+
		"or a repository id — `got1` followed by 52 base32 characters", target, err)
}
