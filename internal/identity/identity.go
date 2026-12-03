// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package identity manages per-repository ML-DSA-87 signing keys, the Ed25519
// routing keys needed by BEP-44, and their versioned self-certifying identifiers.
package identity

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/fsx"
)

// Repository ID generations. v1 embeds an Ed25519 key. v2 embeds the BEP-44
// discovery key and a SHA-384 commitment to the ML-DSA-87 authentication key.
const (
	legacyIDPrefix = "got1"
	idPrefix       = "got2"

	// V2IDPayloadSize is discovery public key || SHA-384(ML-DSA-87 public key).
	V2IDPayloadSize = ed25519.PublicKeySize + sha512.Size384
)

var (
	// ErrBadRepoID reports a malformed or unsupported repository identifier.
	ErrBadRepoID = errors.New("invalid repository id")
	// ErrBadKey reports a key file that is not a usable repository private key.
	ErrBadKey = errors.New("invalid repository key")
)

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// Key is a repository signing key. The zero value is not usable.
type Key struct {
	// priv signs only BEP-44 discovery items. For got2 identities it is not a
	// content-authentication anchor; pq alone authenticates snapshots.
	priv ed25519.PrivateKey
	pq   *mldsa.PrivateKey
}

// Generate creates independent ML-DSA-87 authentication and Ed25519 BEP-44
// discovery keys. The discovery key cannot replace ML-DSA snapshot verification.
func Generate() (*Key, error) {
	legacy, err := GenerateLegacy()
	if err != nil {
		return nil, err
	}
	return legacy.Upgrade()
}

// GenerateLegacy creates a v1 Ed25519 key for compatibility fixtures and
// migration code. New repositories must use Generate instead.
func GenerateLegacy() (*Key, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	return &Key{priv: priv}, nil
}

// Upgrade adds a fresh ML-DSA-87 authentication key while retaining the BEP-44
// routing key. The resulting got2 ID is a new identity and must be shared anew.
func (k *Key) Upgrade() (*Key, error) {
	if k.pq != nil {
		return k, nil
	}
	pq, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return nil, fmt.Errorf("generate ML-DSA-87 key: %w", err)
	}
	return &Key{priv: k.priv, pq: pq}, nil
}

// PostQuantum reports whether this key authenticates snapshots with ML-DSA-87.
func (k *Key) PostQuantum() bool { return k.pq != nil }

// MLDSAPublicKey returns the got2 authentication key, or nil for a legacy key.
func (k *Key) MLDSAPublicKey() *mldsa.PublicKey {
	if k.pq == nil {
		return nil
	}
	return k.pq.PublicKey()
}

// Public returns the BEP-44 discovery public key. For got2 this key only
// routes lookups; it does not authenticate repository content.
func (k *Key) Public() ed25519.PublicKey {
	return k.priv.Public().(ed25519.PublicKey)
}

// Sign returns the Ed25519 signature required by BEP-44 discovery.
func (k *Key) Sign(msg []byte) []byte {
	return ed25519.Sign(k.priv, msg)
}

// SignSnapshot signs content with ML-DSA-87 for got2, or Ed25519 for an
// explicitly loaded legacy key. Callers choose the matching snapshot format.
func (k *Key) SignSnapshot(msg []byte) ([]byte, error) {
	if k.pq == nil {
		return ed25519.Sign(k.priv, msg), nil
	}
	sig, err := k.pq.SignDeterministic(msg, nil)
	if err != nil {
		return nil, fmt.Errorf("sign with ML-DSA-87: %w", err)
	}
	return sig, nil
}

// ID returns the repository identifier derived from this key.
func (k *Key) ID() string {
	if k.pq == nil {
		return RepoIDFromPublic(k.Public())
	}
	return RepoIDFromMLDSA(k.Public(), k.MLDSAPublicKey())
}

// WriteFile stores one legacy key or a got2 key pair as standard PEM/PKCS#8
// blocks with owner-only permissions. Go 1.27 serializes ML-DSA seed keys.
func (k *Key) WriteFile(path string) error {
	der, err := x509.MarshalPKCS8PrivateKey(k.priv)
	if err != nil {
		return fmt.Errorf("marshal discovery key: %w", err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if k.pq != nil {
		der, err = x509.MarshalPKCS8PrivateKey(k.pq)
		if err != nil {
			return fmt.Errorf("marshal ML-DSA-87 key: %w", err)
		}
		encoded = append(encoded, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...)
	}
	return fsx.WriteFileAtomic(path, encoded, 0o600)
}

// LoadFile reads a PEM/PKCS#8 legacy key or got2 key pair, refusing world-readable
// files so an accidental permission slip is caught at load time.
func LoadFile(path string) (*Key, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat repository key %s: %w", path, err)
	}
	if err := checkKeyPermissions(path, info); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read repository key %s: %w", path, err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%w: %s has no PEM block", ErrBadKey, path)
	}
	return parseKeyBlocks(path, data)
}

func parseKeyBlocks(path string, data []byte) (*Key, error) {
	key := &Key{}
	for len(data) != 0 {
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "PRIVATE KEY" {
			return nil, fmt.Errorf("%w: %s has a non-PKCS#8 PEM block", ErrBadKey, path)
		}
		data = rest
		if err := key.addPKCS8(path, block.Bytes); err != nil {
			return nil, err
		}
	}
	if key.priv == nil {
		return nil, fmt.Errorf("%w: %s has no Ed25519 BEP-44 discovery key", ErrBadKey, path)
	}
	return key, nil
}

func (k *Key) addPKCS8(path string, der []byte) error {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrBadKey, path, err)
	}
	switch priv := parsed.(type) {
	case ed25519.PrivateKey:
		if k.priv != nil || len(priv) != ed25519.PrivateKeySize {
			return fmt.Errorf("%w: %s has a duplicate or malformed Ed25519 key", ErrBadKey, path)
		}
		k.priv = priv
	case *mldsa.PrivateKey:
		if k.pq != nil || priv.PublicKey().Parameters() != mldsa.MLDSA87() {
			return fmt.Errorf("%w: %s has a duplicate or non-ML-DSA-87 key", ErrBadKey, path)
		}
		k.pq = priv
	default:
		return fmt.Errorf("%w: %s is %T, want Ed25519 or ML-DSA-87", ErrBadKey, path, parsed)
	}
	return nil
}

// RepoIDFromPublic encodes a legacy v1 Ed25519 repository ID.
func RepoIDFromPublic(pub ed25519.PublicKey) string {
	return legacyIDPrefix + encodeRepoID(pub)
}

// RepoIDFromMLDSA encodes a v2 identity: its BEP-44 discovery key followed by
// a SHA-384 commitment to the ML-DSA-87 public key carried in each snapshot.
func RepoIDFromMLDSA(discovery ed25519.PublicKey, signing *mldsa.PublicKey) string {
	digest := sha512.Sum384(signing.Bytes())
	payload := append(append([]byte{}, discovery...), digest[:]...)
	return idPrefix + encodeRepoID(payload)
}

func encodeRepoID(raw []byte) string {
	return strings.ToLower(base32NoPad.EncodeToString(raw))
}

// RepoIDFromPayload canonically encodes a raw got1 or got2 identity payload.
// It is used by versioned locators that carry the payload instead of its text.
func RepoIDFromPayload(payload []byte) (string, error) {
	switch len(payload) {
	case ed25519.PublicKeySize:
		return legacyIDPrefix + encodeRepoID(payload), nil
	case V2IDPayloadSize:
		return idPrefix + encodeRepoID(payload), nil
	default:
		return "", fmt.Errorf("%w: payload is %d bytes, want %d or %d", ErrBadRepoID, len(payload), ed25519.PublicKeySize, V2IDPayloadSize)
	}
}

// ParseRepoID validates either generation and returns its BEP-44 discovery key.
// Callers authenticating snapshots must use the snapshot's generation-specific
// verification path; a got2 discovery key is not an authentication public key.
func ParseRepoID(id string) (ed25519.PublicKey, error) {
	raw, err := RepoIDPayload(id)
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(append([]byte(nil), raw[:ed25519.PublicKeySize]...)), nil
}

// ParseLegacyRepoID decodes only a got1 Ed25519 identity.
func ParseLegacyRepoID(id string) (ed25519.PublicKey, error) {
	if !strings.HasPrefix(id, legacyIDPrefix) {
		return nil, fmt.Errorf("%w: %q lacks the %q prefix", ErrBadRepoID, id, legacyIDPrefix)
	}
	raw, err := decodeRepoID(id, legacyIDPrefix, ed25519.PublicKeySize)
	return ed25519.PublicKey(raw), err
}

// RepoIDPayload validates an ID and returns its raw identity payload.
func RepoIDPayload(id string) ([]byte, error) {
	switch {
	case strings.HasPrefix(id, legacyIDPrefix):
		return decodeRepoID(id, legacyIDPrefix, ed25519.PublicKeySize)
	case strings.HasPrefix(id, idPrefix):
		return decodeRepoID(id, idPrefix, V2IDPayloadSize)
	default:
		return nil, fmt.Errorf("%w: %q lacks a supported got1/got2 prefix", ErrBadRepoID, id)
	}
}

func decodeRepoID(id, prefix string, size int) ([]byte, error) {
	encoded := strings.ToUpper(strings.TrimPrefix(id, prefix))
	raw, err := base32NoPad.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrBadRepoID, id, err)
	}
	if len(raw) != size {
		return nil, fmt.Errorf("%w: %q decodes to %d bytes, want %d", ErrBadRepoID, id, len(raw), size)
	}
	return raw, nil
}

// VerifyMLDSARepoID binds a snapshot-supplied ML-DSA-87 key to the got2 ID.
// Without this check the signed public-key field would be a movable trust root.
func VerifyMLDSARepoID(id string, pub *mldsa.PublicKey) error {
	if pub == nil || pub.Parameters() != mldsa.MLDSA87() {
		return fmt.Errorf("%w: snapshot key is not ML-DSA-87", ErrBadRepoID)
	}
	if !strings.HasPrefix(id, idPrefix) {
		return fmt.Errorf("%w: %q lacks the %q prefix", ErrBadRepoID, id, idPrefix)
	}
	raw, err := decodeRepoID(id, idPrefix, V2IDPayloadSize)
	if err != nil {
		return err
	}
	digest := sha512.Sum384(pub.Bytes())
	if subtle.ConstantTimeCompare(raw[ed25519.PublicKeySize:], digest[:]) != 1 {
		return fmt.Errorf("%w: ML-DSA-87 public key does not match repository id", ErrBadRepoID)
	}
	return nil
}
