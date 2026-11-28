// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch

import (
	"fmt"
	"os"
	"path/filepath"
)

// lockFile is the per-repository cache lock name.
const lockFile = "lock"

// lockRepo takes an exclusive lock on a repository cache directory and returns
// the release function.
//
// Git spawns one remote helper per operation, and a single clone performs more
// than one, so two helpers can fetch the same repository concurrently. Without
// this lock they would build the same staging mirror at the same time and one
// would install an empty mirror over the other's work.
//
// The advisory-lock primitive is the one part of the cache path that has no
// portable Go equivalent, so it lives behind build tags: flock(2) on unix,
// LockFileEx on Windows. Everything here is shared.
func lockRepo(dir string) (func(), error) {
	path := filepath.Join(dir, lockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open cache lock %s: %w", path, err)
	}
	if err := lockFileExclusive(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock cache %s: %w", dir, err)
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

// cacheLockFile is the cache-root lock name. It sits beside the repositories
// and the shared chunk store and guards the store as a whole.
const cacheLockFile = "cache.lock"

// LockCache takes a lock on the cache root and returns the release function.
// A shared lock is what every byte holder takes for as long as it runs: Fetch
// holds one until the result is closed, and a serving node holds one for its
// whole life. The exclusive lock is what `got cache prune` takes, so it never
// deletes a pack a concurrent fetch is about to hand to index-pack, never
// deletes a file a serving peer has open (Windows refuses that outright), and
// never competes with another prune. Shared holders run together; prune waits
// for all of them.
func LockCache(root string, exclusive bool) (func(), error) {
	path := filepath.Join(root, cacheLockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open cache lock %s: %w", path, err)
	}
	var lockErr error
	if exclusive {
		lockErr = lockFileExclusive(f)
	} else {
		lockErr = lockFileShared(f)
	}
	if lockErr != nil {
		f.Close()
		return nil, fmt.Errorf("lock cache root %s: %w", root, lockErr)
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}
