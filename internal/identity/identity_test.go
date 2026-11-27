// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateAndID(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	id := key.ID()
	if !strings.HasPrefix(id, idPrefix) {
		t.Fatalf("id %q lacks prefix %q", id, idPrefix)
	}
	if len(id) != len(idPrefix)+52 {
		t.Fatalf("id %q has length %d, want %d", id, len(id), len(idPrefix)+52)
	}
	pub, err := ParseRepoID(id)
	if err != nil {
		t.Fatalf("ParseRepoID(%q): %v", id, err)
	}
	if !pub.Equal(key.Public()) {
		t.Fatal("parsed public key does not match generated key")
	}
}

func TestParseRepoIDRejects(t *testing.T) {
	good := RepoIDFromPublic(make([]byte, ed25519.PublicKeySize))
	tests := []struct{ name, in string }{
		{"empty", ""},
		{"wrong prefix", "got2" + strings.TrimPrefix(good, "got1")},
		{"bad base32", "got1!!!!"},
		{"short key", "got1" + strings.ToLower(base32NoPad.EncodeToString(make([]byte, 16)))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseRepoID(tt.in); err == nil {
				t.Fatalf("ParseRepoID(%q) succeeded, want error", tt.in)
			}
		})
	}
}

func TestKeyFileRoundTrip(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	path := filepath.Join(t.TempDir(), "keys", "repository.ed25519")
	if err := key.WriteFile(path); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key permissions %#o, want 0600", perm)
	}
	loaded, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if loaded.ID() != key.ID() {
		t.Fatalf("reloaded id %q, want %q", loaded.ID(), key.ID())
	}
	msg := []byte("payload")
	if !ed25519.Verify(loaded.Public(), msg, key.Sign(msg)) {
		t.Fatal("signature from original key does not verify with reloaded key")
	}
}

func TestLoadFileRejectsLoosePermissions(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	path := filepath.Join(t.TempDir(), "repository.ed25519")
	if err := key.WriteFile(path); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("LoadFile accepted 0644 key, want error")
	}
}

func TestLoadFileRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repository.ed25519")
	if err := os.WriteFile(path, []byte("not a pem"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("LoadFile accepted non-PEM file, want error")
	}
}
