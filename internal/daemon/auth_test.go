// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The remote Basic credential tests (plan/daemon.md §6): a salted,
// memory-hard password store the operator provisions as a file, verified
// with constant-time comparison, throttled per user and source, and never
// rendered into logs or status.

func TestAuthStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "basic.json")
	if err := WriteCredentialFile(path, []CredentialRecord{NewCredentialRecord("alice", "s3cret", true)}); err != nil {
		t.Fatalf("WriteCredentialFile: %v", err)
	}
	store, err := LoadCredentialStore(path)
	if err != nil {
		t.Fatalf("LoadCredentialStore: %v", err)
	}
	rec, ok := store.Lookup("alice")
	if !ok {
		t.Fatal("alice missing from the store")
	}
	if !rec.Admin {
		t.Fatal("alice lost her admin role")
	}
	if !store.Verify("alice", "s3cret") {
		t.Fatal("correct password rejected")
	}
	if store.Verify("alice", "wrong") {
		t.Fatal("wrong password accepted")
	}
	if store.Verify("bob", "s3cret") {
		t.Fatal("unknown user accepted")
	}
}

func TestAuthStoreRejectsDisabledUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "basic.json")
	rec := NewCredentialRecord("carol", "pw", false)
	rec.Enabled = false
	if err := WriteCredentialFile(path, []CredentialRecord{rec}); err != nil {
		t.Fatalf("WriteCredentialFile: %v", err)
	}
	store, err := LoadCredentialStore(path)
	if err != nil {
		t.Fatalf("LoadCredentialStore: %v", err)
	}
	if store.Verify("carol", "pw") {
		t.Fatal("disabled user verified")
	}
}

func TestAuthStoreRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	if _, err := LoadCredentialStore(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v, want os.ErrNotExist", err)
	}
	garbage := filepath.Join(dir, "garbage.json")
	if err := os.WriteFile(garbage, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredentialStore(garbage); !errors.Is(err, ErrBadCredentialFile) {
		t.Fatalf("garbage file: %v, want ErrBadCredentialFile", err)
	}
	empty := filepath.Join(dir, "empty.json")
	if err := WriteCredentialFile(empty, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredentialStore(empty); !errors.Is(err, ErrBadCredentialFile) {
		t.Fatalf("credential file with no users: %v, want ErrBadCredentialFile", err)
	}
	dupe := filepath.Join(dir, "dupe.json")
	if err := WriteCredentialFile(dupe, []CredentialRecord{
		NewCredentialRecord("dave", "pw", false), NewCredentialRecord("dave", "other", false),
	}); err == nil {
		t.Fatal("duplicate user accepted by WriteCredentialFile")
	}
}

// TestAuthStoreHashesAreUniqueAndSalted pins the memory-hard KDF use: two
// records for the same password share neither salt nor hash, and the stored
// material never contains the password itself.
func TestAuthStoreHashesAreUniqueAndSalted(t *testing.T) {
	a := NewCredentialRecord("a", "same-password", false)
	b := NewCredentialRecord("b", "same-password", false)
	if string(a.Salt) == string(b.Salt) {
		t.Fatal("two records share a salt")
	}
	if string(a.Hash) == string(b.Hash) {
		t.Fatal("two records derived the same authenticator")
	}
	for _, rec := range []CredentialRecord{a, b} {
		if strings.Contains(string(rec.Hash), "same-password") {
			t.Fatal("password present in stored material")
		}
		if len(rec.Salt) < 16 {
			t.Fatalf("salt %d bytes, want at least 16", len(rec.Salt))
		}
		if len(rec.Hash) < 32 {
			t.Fatalf("derived key %d bytes, want at least 32", len(rec.Hash))
		}
	}
}

// TestCredentialRedaction proves the stored material never reaches a String
// or formatted rendering: the §6 rule that credentials and their hashes must
// not appear in logs or diagnostics.
func TestCredentialRedaction(t *testing.T) {
	rec := NewCredentialRecord("eve", "hunter2", false)
	rendered := rec.String() + CredentialRecord{}.String()
	for _, secret := range []string{"hunter2", string(rec.Hash), string(rec.Salt)} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("rendering %q exposes stored secret material", rendered)
		}
	}
}

// TestAuthThrottling pins per-user throttling: repeated failures eventually
// deny even the correct password, with a generic error, while a failing
// attacker does not lock out a different user (§6).
func TestAuthThrottling(t *testing.T) {
	store := newTestStore(t, "alice", "pw", "bob", "pw2")
	verifier := NewThrottledVerifier(store, 3, time.Minute)
	for i := 0; i < 3; i++ {
		if verifier.Verify("alice", "bad", "10.0.0.9") {
			t.Fatalf("failure %d accepted", i+1)
		}
	}
	// Throttled: even the correct password is denied now, generically.
	if verifier.Verify("alice", "pw", "10.0.0.9") {
		t.Fatal("throttled user verified")
	}
	if !verifier.Throttled("alice", "10.0.0.9") {
		t.Fatal("alice is not marked throttled")
	}
	// A different user from the same source is unaffected.
	if !verifier.Verify("bob", "pw2", "10.0.0.9") {
		t.Fatal("bob locked out by alice's failures")
	}
	// The same user from a different source is unaffected too.
	if !verifier.Verify("alice", "pw", "10.0.1.1") {
		t.Fatal("alice locked out on an unrelated source")
	}
	// The window expires: a fresh lockout under a tiny window clears.
	expiry := NewThrottledVerifier(store, 1, time.Millisecond)
	if expiry.Verify("alice", "bad", "10.0.0.9") {
		t.Fatal("bad password accepted")
	}
	time.Sleep(5 * time.Millisecond)
	if expiry.Throttled("alice", "10.0.0.9") {
		t.Fatal("throttle did not expire")
	}
	if !expiry.Verify("alice", "pw", "10.0.0.9") {
		t.Fatal("correct password still rejected after the window")
	}
}

// TestAuthThrottleBoundedMemory proves the failure table cannot grow without
// bound under an attacker inventing users: beyond the cap the oldest
// entries are dropped and verification still works (§6 finite limits).
func TestAuthThrottleBoundedMemory(t *testing.T) {
	store := newTestStore(t, "alice", "pw")
	verifier := NewThrottledVerifier(store, 1, time.Minute)
	for i := 0; i < 4*throttleMaxSources; i++ {
		verifier.Verify(userForFuzz(i), "bad", addrForFuzz(i))
	}
	if got := len(verifier.failures); got > throttleMaxSources {
		t.Fatalf("failure table holds %d sources, want at most %d", got, throttleMaxSources)
	}
	if !verifier.Verify("alice", "pw", "10.9.9.9") {
		t.Fatal("legitimate verify broken by the bounded table")
	}
}

func newTestStore(t *testing.T, users ...string) *CredentialStore {
	t.Helper()
	var recs []CredentialRecord
	for i := 0; i+1 < len(users); i += 2 {
		recs = append(recs, NewCredentialRecord(users[i], users[i+1], false))
	}
	return NewCredentialStore(recs)
}

func userForFuzz(i int) string { return "u" + string(rune('a'+i%26)) + strconv.Itoa(i) }
func addrForFuzz(i int) string { return "10.0.0." + strconv.Itoa(i%200+1) + ":" + strconv.Itoa(i) }
