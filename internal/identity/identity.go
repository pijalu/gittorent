// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package identity manages the per-repository Ed25519 signing key and the
// stable repository identifier derived from its public key.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/fsx"
)

// idPrefix versions the repository ID encoding so a future scheme can be
// distinguished without breaking configured remotes.
const idPrefix = "got1"

var (
	// ErrBadRepoID reports a malformed or unsupported repository identifier.
	ErrBadRepoID = errors.New("invalid repository id")
	// ErrBadKey reports a key file that is not a usable Ed25519 private key.
	ErrBadKey = errors.New("invalid repository key")
)

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// Key is a repository signing key. The zero value is not usable.
type Key struct {
	priv ed25519.PrivateKey
}

// Generate creates a new random repository key.
func Generate() (*Key, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	return &Key{priv: priv}, nil
}

// Public returns the repository public key.
func (k *Key) Public() ed25519.PublicKey {
	return k.priv.Public().(ed25519.PublicKey)
}

// Sign returns a raw Ed25519 signature over msg.
func (k *Key) Sign(msg []byte) []byte {
	return ed25519.Sign(k.priv, msg)
}

// ID returns the repository identifier derived from this key.
func (k *Key) ID() string {
	return RepoIDFromPublic(k.Public())
}

// WriteFile stores the key as PEM-encoded PKCS#8 with owner-only permissions.
func (k *Key) WriteFile(path string) error {
	der, err := x509.MarshalPKCS8PrivateKey(k.priv)
	if err != nil {
		return fmt.Errorf("marshal repository key: %w", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := fsx.WriteFileAtomic(path, block, 0o600); err != nil {
		return err
	}
	return nil
}

// LoadFile reads a PEM-encoded PKCS#8 Ed25519 key, refusing world-readable
// files so an accidental permission slip is caught at load time.
func LoadFile(path string) (*Key, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat repository key %s: %w", path, err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("repository key %s has permissions %#o; require 0600", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read repository key %s: %w", path, err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%w: %s has no PEM block", ErrBadKey, path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrBadKey, path, err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: %s is %T, want Ed25519", ErrBadKey, path, parsed)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: %s has %d key bytes", ErrBadKey, path, len(priv))
	}
	return &Key{priv: priv}, nil
}

// RepoIDFromPublic encodes a public key as a versioned repository ID.
func RepoIDFromPublic(pub ed25519.PublicKey) string {
	enc := strings.ToLower(base32NoPad.EncodeToString(pub))
	return idPrefix + enc
}

// ParseRepoID decodes a repository ID into its public key.
func ParseRepoID(id string) (ed25519.PublicKey, error) {
	if !strings.HasPrefix(id, idPrefix) {
		return nil, fmt.Errorf("%w: %q lacks the %q prefix", ErrBadRepoID, id, idPrefix)
	}
	encoded := strings.ToUpper(strings.TrimPrefix(id, idPrefix))
	raw, err := base32NoPad.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrBadRepoID, id, err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: %q decodes to %d bytes, want %d", ErrBadRepoID, id, len(raw), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}
