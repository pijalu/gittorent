// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package snapshot defines the signed, immutable snapshot record that binds a
// repository identity to a set of refs and torrent artifacts.
package snapshot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/refs"
)

// Format is the post-quantum snapshot schema produced by this implementation.
// LegacyFormat remains readable only with explicit operator opt-in.
const (
	LegacyFormat = 1
	Format       = 2

	// EnvAllowLegacy permits Ed25519-only v1 snapshots for migration only.
	// New publications always use ML-DSA-87 and never consult this setting.
	EnvAllowLegacy = "GOT_ALLOW_LEGACY_ED25519"
)

// ObjectFormatSHA1 is the only Git object format supported by the MVP.
const ObjectFormatSHA1 = "sha1"

// Artifact kinds and roles. Snapshots v1 and v2 carry full chunks only: the
// delta role and the prerequisite list it needed were removed from the schema,
// because content-addressed chunks already make updates incremental and a
// delta could never be a self-contained, fork-seedable artifact (plan.md
// §1.2 decision 3).
const (
	// KindGitPack is a self-contained Git pack holding a content-addressed
	// chunk of a publication's objects (plan.md §3.2d).
	KindGitPack = "git-pack"
	RoleBase    = "base"
)

// Limits bound attacker-controlled input before allocation. MaxArtifacts is
// generous because one artifact is one chunk: a publication of a large repository
// is a long list of small packs, not a single bundle.
const (
	MaxArtifacts     = 4096
	MaxSnapshotBytes = 1 << 20
)

// Signing domains separate both protocol generations and every other key use.
const (
	legacySigningDomain = "got/snapshot/v1\x00"
	signingDomain       = "got/snapshot/v2\x00"
)

var (
	// ErrBadSignature reports a signature that does not verify.
	ErrBadSignature = errors.New("snapshot signature verification failed")
	// ErrInvalidSnapshot reports a structurally invalid snapshot record.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrUnsupported reports a well-formed record this build cannot use.
	ErrUnsupported = errors.New("unsupported snapshot")
	// ErrLegacyAuthentication rejects Ed25519-only snapshots unless explicitly enabled.
	ErrLegacyAuthentication = errors.New("legacy Ed25519 snapshot authentication is disabled")
)

// Head identifies the default branch and its commit.
type Head struct {
	Ref string `json:"ref"`
	OID string `json:"oid"`
}

// Artifact describes one immutable torrent artifact.
type Artifact struct {
	Kind          string `json:"kind"`
	Role          string `json:"role"`
	InfoHash      string `json:"infoHash"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size"`
	CreationToken int64  `json:"creationToken"`
}

// Snapshot is the signed publication record.
type Snapshot struct {
	Format       int                        `json:"format"`
	Repository   string                     `json:"repository"`
	Sequence     int64                      `json:"sequence"`
	ObjectFormat string                     `json:"objectFormat"`
	Head         Head                       `json:"head"`
	Refs         map[string]string          `json:"refs"`
	Artifacts    []Artifact                 `json:"artifacts"`
	Previous     *string                    `json:"previous"`
	Upstream     *string                    `json:"upstream"`
	PublishedAt  string                     `json:"publishedAt"`
	Extensions   map[string]json.RawMessage `json:"extensions"`
	// PublicKey carries the base64 ML-DSA-87 key in v2. Its SHA-384 digest is
	// committed by the got2 repository ID. It is empty and omitted in v1.
	PublicKey string `json:"publicKey,omitempty"`
	Signature string `json:"signature"`
}

// Decode strictly parses a snapshot, rejecting unknown top-level fields so a
// peer cannot smuggle semantics past verification.
func Decode(data []byte) (*Snapshot, error) {
	if len(data) > MaxSnapshotBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrInvalidSnapshot, len(data), MaxSnapshotBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var s Snapshot
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSnapshot, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: trailing data after snapshot object", ErrInvalidSnapshot)
	}
	return &s, nil
}

// Encode renders the record as indented JSON for storage. Signatures cover
// CanonicalBytes, not this encoding.
func (s *Snapshot) Encode() ([]byte, error) {
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return append(out, '\n'), nil
}

// CanonicalBytes returns the byte string covered by the signature: the record
// with an empty signature field, encoded deterministically, prefixed with a
// domain-separation string.
func (s *Snapshot) CanonicalBytes() ([]byte, error) {
	unsigned := *s
	unsigned.Signature = ""
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(&unsigned); err != nil {
		return nil, fmt.Errorf("encode canonical snapshot: %w", err)
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")
	domain := signingDomain
	if s.Format == LegacyFormat {
		domain = legacySigningDomain
	}
	out := make([]byte, 0, len(domain)+len(body))
	out = append(out, domain...)
	return append(out, body...), nil
}

// Sign sets the signature using the key's generation-matching algorithm.
func (s *Snapshot) Sign(key *identity.Key) error {
	if key.PostQuantum() && s.Format != Format || !key.PostQuantum() && s.Format != LegacyFormat {
		return fmt.Errorf("%w: key and snapshot format %d do not match", ErrUnsupported, s.Format)
	}
	if key.PostQuantum() {
		s.PublicKey = base64.StdEncoding.EncodeToString(key.MLDSAPublicKey().Bytes())
	}
	msg, err := s.CanonicalBytes()
	if err != nil {
		return err
	}
	sig, err := key.SignSnapshot(msg)
	if err != nil {
		return err
	}
	s.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// Verify checks a legacy Ed25519 signature. It deliberately rejects v2 so the
// BEP-44 discovery key can never be substituted for the ML-DSA-87 key.
func (s *Snapshot) Verify(pub ed25519.PublicKey) error {
	if s.Format != LegacyFormat {
		return fmt.Errorf("%w: Ed25519 verification is limited to snapshot v1", ErrUnsupported)
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil {
		return fmt.Errorf("%w: signature is not base64: %v", ErrBadSignature, err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: signature is %d bytes", ErrBadSignature, len(sig))
	}
	msg, err := s.CanonicalBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sig) {
		return ErrBadSignature
	}
	return nil
}

// Digest returns the hex SHA-256 of the canonical bytes. Two records with the
// same sequence but different digests are a conflict.
func (s *Snapshot) Digest() (string, error) {
	msg, err := s.CanonicalBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(msg)
	return hex.EncodeToString(sum[:]), nil
}

// Validate checks structure and internal consistency. It does not check the
// signature; use ValidateForRepository for untrusted input.
func (s *Snapshot) Validate() error {
	if err := s.validateFormatAndIdentity(); err != nil {
		return err
	}
	if s.Sequence < 1 {
		return fmt.Errorf("%w: sequence %d must be positive", ErrInvalidSnapshot, s.Sequence)
	}
	if s.PublishedAt != "" {
		if _, err := time.Parse(time.RFC3339, s.PublishedAt); err != nil {
			return fmt.Errorf("%w: publishedAt %q is not RFC3339", ErrInvalidSnapshot, s.PublishedAt)
		}
	}
	if s.Previous != nil && !refs.ValidSHA256(*s.Previous) {
		return fmt.Errorf("%w: previous digest %q is not a sha256", ErrInvalidSnapshot, *s.Previous)
	}
	if s.Upstream != nil {
		if _, err := identity.ParseRepoID(*s.Upstream); err != nil {
			return fmt.Errorf("%w: upstream: %v", ErrInvalidSnapshot, err)
		}
	}
	if err := validateRefs(s); err != nil {
		return err
	}
	return validateArtifacts(s.Artifacts)
}

func (s *Snapshot) validateFormatAndIdentity() error {
	if s.Format != LegacyFormat && s.Format != Format {
		return fmt.Errorf("%w: format %d, this build supports %d and legacy %d", ErrUnsupported, s.Format, Format, LegacyFormat)
	}
	if s.ObjectFormat != ObjectFormatSHA1 {
		return fmt.Errorf("%w: object format %q, this build supports %q", ErrUnsupported, s.ObjectFormat, ObjectFormatSHA1)
	}
	if s.Format == LegacyFormat {
		if _, err := identity.ParseLegacyRepoID(s.Repository); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidSnapshot, err)
		}
		if s.PublicKey != "" {
			return fmt.Errorf("%w: legacy snapshot carries an ML-DSA public key", ErrInvalidSnapshot)
		}
		return nil
	}
	_, err := s.mldsaPublicKey()
	return err
}

// ValidateFor validates a legacy snapshot against an Ed25519 key. New callers
// handling untrusted input use ValidateForRepository to select the safe path.
func (s *Snapshot) ValidateFor(pub ed25519.PublicKey) error {
	if s.Format != LegacyFormat {
		return fmt.Errorf("%w: legacy validation received format %d", ErrUnsupported, s.Format)
	}
	if err := s.Validate(); err != nil {
		return err
	}
	if got, want := s.Repository, identity.RepoIDFromPublic(pub); got != want {
		return fmt.Errorf("%w: repository %q does not match key %q", ErrInvalidSnapshot, got, want)
	}
	return s.Verify(pub)
}

// ValidateForRepository validates and authenticates either generation against
// the identity in the record. Ed25519-only v1 requires explicit migration opt-in;
// v2 always requires ML-DSA-87 and binds the supplied key to the got2 ID.
func (s *Snapshot) ValidateForRepository() error {
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Format == LegacyFormat {
		if os.Getenv(EnvAllowLegacy) != "1" {
			return fmt.Errorf("%w; set %s=1 only while migrating to got2/ML-DSA-87", ErrLegacyAuthentication, EnvAllowLegacy)
		}
		pub, err := identity.ParseLegacyRepoID(s.Repository)
		if err != nil {
			return err
		}
		return s.Verify(pub)
	}
	return s.verifyMLDSA()
}

func (s *Snapshot) mldsaPublicKey() (*mldsa.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: ML-DSA public key is not base64", ErrInvalidSnapshot)
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA87(), raw)
	if err != nil {
		return nil, fmt.Errorf("%w: ML-DSA-87 public key: %v", ErrInvalidSnapshot, err)
	}
	if err := identity.VerifyMLDSARepoID(s.Repository, pub); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSnapshot, err)
	}
	return pub, nil
}

func (s *Snapshot) verifyMLDSA() error {
	pub, err := s.mldsaPublicKey()
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil {
		return fmt.Errorf("%w: signature is not base64: %v", ErrBadSignature, err)
	}
	if len(sig) != mldsa.MLDSA87().SignatureSize() {
		return fmt.Errorf("%w: ML-DSA-87 signature is %d bytes", ErrBadSignature, len(sig))
	}
	msg, err := s.CanonicalBytes()
	if err != nil {
		return err
	}
	if err := mldsa.Verify(pub, msg, sig, nil); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	return nil
}

// ArtifactByInfoHash returns the artifact with the given info-hash.
func (s *Snapshot) ArtifactByInfoHash(infoHash string) (Artifact, bool) {
	for _, a := range s.Artifacts {
		if a.InfoHash == infoHash {
			return a, true
		}
	}
	return Artifact{}, false
}

func validateRefs(s *Snapshot) error {
	if len(s.Refs) == 0 {
		return fmt.Errorf("%w: refs must not be empty", ErrInvalidSnapshot)
	}
	if len(s.Refs) > refs.MaxRefs {
		return fmt.Errorf("%w: %d refs exceeds limit %d", ErrInvalidSnapshot, len(s.Refs), refs.MaxRefs)
	}
	for name, oid := range s.Refs {
		if !refs.IsPublic(name) {
			return fmt.Errorf("%w: ref %q is outside the published namespaces", ErrInvalidSnapshot, name)
		}
		if !refs.ValidOID(oid) {
			return fmt.Errorf("%w: ref %q has invalid object id %q", ErrInvalidSnapshot, name, oid)
		}
	}
	if !refs.IsPublic(s.Head.Ref) {
		return fmt.Errorf("%w: head ref %q is outside the published namespaces", ErrInvalidSnapshot, s.Head.Ref)
	}
	if s.Head.OID != s.Refs[s.Head.Ref] {
		return fmt.Errorf("%w: head %s@%s does not match refs", ErrInvalidSnapshot, s.Head.Ref, s.Head.OID)
	}
	return nil
}

func validateArtifacts(artifacts []Artifact) error {
	if len(artifacts) == 0 {
		return fmt.Errorf("%w: at least one artifact is required", ErrInvalidSnapshot)
	}
	if len(artifacts) > MaxArtifacts {
		return fmt.Errorf("%w: %d artifacts exceeds limit %d", ErrInvalidSnapshot, len(artifacts), MaxArtifacts)
	}
	seen := make(map[string]struct{}, len(artifacts))
	for i, a := range artifacts {
		if err := validateArtifact(a); err != nil {
			return fmt.Errorf("%w: artifact %d: %w", ErrInvalidSnapshot, i, err)
		}
		if _, dup := seen[a.InfoHash]; dup {
			return fmt.Errorf("%w: duplicate info-hash %s", ErrInvalidSnapshot, a.InfoHash)
		}
		seen[a.InfoHash] = struct{}{}
	}
	return nil
}

func validateArtifact(a Artifact) error {
	if a.Kind != KindGitPack {
		return fmt.Errorf("%w: kind %q", ErrUnsupported, a.Kind)
	}
	if a.Role != RoleBase {
		return fmt.Errorf("%w: role %q: snapshot v1 carries full chunks only, not deltas", ErrUnsupported, a.Role)
	}
	if !refs.ValidOID(a.InfoHash) {
		return fmt.Errorf("infoHash %q is not a 20-byte hex info-hash", a.InfoHash)
	}
	if !refs.ValidSHA256(a.SHA256) {
		return fmt.Errorf("sha256 %q is not a sha256 digest", a.SHA256)
	}
	if a.Size <= 0 {
		return fmt.Errorf("size %d must be positive", a.Size)
	}
	if a.CreationToken < 0 {
		return fmt.Errorf("creationToken %d must not be negative", a.CreationToken)
	}
	return nil
}
