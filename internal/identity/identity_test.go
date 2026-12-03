// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package identity

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/pem"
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
	if !strings.HasPrefix(id, "got1") {
		t.Fatalf("id %q lacks ML-DSA-87 got1 prefix", id)
	}
	if len(id) != len(idPrefix)+128 {
		t.Fatalf("id %q has length %d, want %d", id, len(id), len(idPrefix)+128)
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
	good := idPrefix + strings.ToLower(base32NoPad.EncodeToString(make([]byte, IDPayloadSize)))
	tests := []struct{ name, in string }{
		{"empty", ""},
		{"wrong prefix", "got9" + strings.TrimPrefix(good, "got1")},
		{"bad base32", "got1!!!!"},
		{"short key", "got1" + strings.ToLower(base32NoPad.EncodeToString(make([]byte, 16)))},
		{"former discovery-only identity", "got1" + strings.ToLower(base32NoPad.EncodeToString(make([]byte, ed25519.PublicKeySize)))},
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
	path := filepath.Join(t.TempDir(), "keys", "repository.mldsa87.pem")
	if err := key.WriteFile(path); err != nil {
		t.Fatalf("WriteFile: %v", err)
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
		t.Fatal("discovery signature from original key does not verify with reloaded key")
	}
	sig, err := loaded.SignSnapshot(msg)
	if err != nil {
		t.Fatalf("SignSnapshot: %v", err)
	}
	if err := mldsa.Verify(loaded.MLDSAPublicKey(), msg, sig, nil); err != nil {
		t.Fatalf("ML-DSA-87 signature from reloaded key: %v", err)
	}
}

func TestIdentityBindsMLDSAKey(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyMLDSARepoID(key.ID(), key.MLDSAPublicKey()); err != nil {
		t.Fatalf("own ML-DSA key rejected: %v", err)
	}
	other, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyMLDSARepoID(key.ID(), other.MLDSAPublicKey()); err == nil {
		t.Fatal("repository ID accepted a different ML-DSA key")
	}
}

func TestLoadFileRejectsDiscoveryOnlyKey(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key.priv)
	if err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	path := filepath.Join(t.TempDir(), "repository.mldsa87.pem")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), "no ML-DSA-87") {
		t.Fatalf("LoadFile discovery-only key error = %v", err)
	}
}

func TestLoadFileRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repository.mldsa87.pem")
	if err := os.WriteFile(path, []byte("not a pem"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadFile(path); err == nil {
		t.Fatal("LoadFile accepted non-PEM file, want error")
	}
}
