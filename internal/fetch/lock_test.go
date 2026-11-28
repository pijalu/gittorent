// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch

import (
	"testing"
	"time"
)

// TestLockRepoSerializes proves the cache lock is mutually exclusive across
// descriptors and releases cleanly. Both platform backends are exercised: flock
// on unix and LockFileEx on Windows, without a build tag in the test.
func TestLockRepoSerializes(t *testing.T) {
	dir := t.TempDir()

	unlock, err := lockRepo(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	// The second acquisition must block while the first lock is held. Signal
	// from inside the goroutine so a timeout means "did not block", not "slow".
	acquired := make(chan func(), 1)
	go func() {
		release, err := lockRepo(dir)
		if err != nil {
			acquired <- nil
			return
		}
		acquired <- release
	}()

	select {
	case release := <-acquired:
		if release != nil {
			release()
		}
		t.Fatal("second lock acquired while the first was held")
	case <-time.After(200 * time.Millisecond):
		// Still blocked: that is the contract.
	}

	unlock()

	select {
	case release := <-acquired:
		if release == nil {
			t.Fatal("second lock failed after the first was released")
		}
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("second lock never acquired after the first was released")
	}
}

// TestLockCacheSharedHoldersCoexist proves the cache-root lock is a read-write
// lock: any number of shared holders run together, which is what concurrent
// fetches and a serving node rely on to share one cache.
func TestLockCacheSharedHoldersCoexist(t *testing.T) {
	root := t.TempDir()

	first, err := LockCache(root, false)
	if err != nil {
		t.Fatalf("first shared lock: %v", err)
	}
	defer first()

	second, err := LockCache(root, false)
	if err != nil {
		t.Fatalf("second shared lock blocked the first: %v", err)
	}
	defer second()
}

// TestLockCacheExclusiveWaitsForShared proves the prune side of the contract:
// an exclusive request blocks while any shared holder runs, proceeds once the
// last one is gone, and keeps new shared holders out while it holds the lock.
func TestLockCacheExclusiveWaitsForShared(t *testing.T) {
	root := t.TempDir()

	acquire := func(exclusive bool) <-chan func() {
		acquired := make(chan func(), 1)
		go func() {
			release, err := LockCache(root, exclusive)
			if err != nil {
				acquired <- nil
				return
			}
			acquired <- release
		}()
		return acquired
	}

	shared, err := LockCache(root, false)
	if err != nil {
		t.Fatalf("shared lock: %v", err)
	}

	exclusive := acquire(true)
	select {
	case release := <-exclusive:
		if release != nil {
			release()
		}
		t.Fatal("exclusive lock acquired while a shared holder ran")
	case <-time.After(200 * time.Millisecond):
		// Still blocked: that is the contract.
	}

	shared()
	var exclusiveRelease func()
	select {
	case exclusiveRelease = <-exclusive:
	case <-time.After(5 * time.Second):
		t.Fatal("exclusive lock never acquired after the shared holder left")
	}

	blocked := acquire(false)
	select {
	case release := <-blocked:
		if release != nil {
			release()
		}
		t.Fatal("shared lock acquired while prune held the exclusive")
	case <-time.After(200 * time.Millisecond):
	}

	exclusiveRelease()
	select {
	case release := <-blocked:
		if release == nil {
			t.Fatal("shared lock failed after the exclusive was released")
		}
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("shared lock never acquired after the exclusive was released")
	}
}
