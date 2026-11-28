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
