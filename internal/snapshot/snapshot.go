// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package snapshot defines the signed, immutable snapshot record that binds a
// repository identity to a set of refs and torrent artifacts.
package snapshot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/refs"
)

// Format is the snapshot schema version produced by this implementation.
const Format = 1

// ObjectFormatSHA1 is the only Git object format supported by the MVP.
const ObjectFormatSHA1 = "sha1"

// Artifact kinds and roles.
const (
	// KindGitPack is a self-contained Git pack holding a content-addressed
	// chunk of a publication's objects (plan.md §3.2d).
	KindGitPack = "git-pack"
	RoleBase   = "base"
	RoleDelta  = "delta"
)

// Limits bound attacker-controlled input before allocation. MaxArtifacts is
// generous because one artifact is one chunk: a publication of a large repository
// is a long list of small packs, not a single bundle.
const (
	MaxArtifacts     = 4096
	MaxPrerequisites = 128
	MaxSnapshotBytes = 1 << 20
)

// signingDomain separates snapshot signatures from any other use of the key.
const signingDomain = "got/snapshot/v1\x00"

var (
	// ErrBadSignature reports a signature that does not verify.
	ErrBadSignature = errors.New("snapshot signature verification failed")
	// ErrInvalidSnapshot reports a structurally invalid snapshot record.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrUnsupported reports a well-formed record this build cannot use.
	ErrUnsupported = errors.New("unsupported snapshot")
)

// Head identifies the default branch and its commit.
type Head struct {
	Ref string `json:"ref"`
	OID string `json:"oid"`
}

// Artifact describes one immutable torrent artifact.
type Artifact struct {
	Kind          string   `json:"kind"`
	Role          string   `json:"role"`
	InfoHash      string   `json:"infoHash"`
	SHA256        string   `json:"sha256"`
	Size          int64    `json:"size"`
	CreationToken int64    `json:"creationToken"`
	Prerequisites []string `json:"prerequisites,omitempty"`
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
	Signature    string                     `json:"signature"`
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
	out := make([]byte, 0, len(signingDomain)+len(body))
	out = append(out, signingDomain...)
	return append(out, body...), nil
}

// Sign sets the signature field using the repository key.
func (s *Snapshot) Sign(key *identity.Key) error {
	msg, err := s.CanonicalBytes()
	if err != nil {
		return err
	}
	s.Signature = base64.StdEncoding.EncodeToString(key.Sign(msg))
	return nil
}

// Verify checks the signature against a repository public key.
func (s *Snapshot) Verify(pub ed25519.PublicKey) error {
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
// signature; use ValidateFor for untrusted input.
func (s *Snapshot) Validate() error {
	if s.Format != Format {
		return fmt.Errorf("%w: format %d, this build supports %d", ErrUnsupported, s.Format, Format)
	}
	if s.ObjectFormat != ObjectFormatSHA1 {
		return fmt.Errorf("%w: object format %q, this build supports %q", ErrUnsupported, s.ObjectFormat, ObjectFormatSHA1)
	}
	if _, err := identity.ParseRepoID(s.Repository); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSnapshot, err)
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

// ValidateFor validates structure, binds the record to pub, and verifies the
// signature. Call this on every descriptor received from the network.
func (s *Snapshot) ValidateFor(pub ed25519.PublicKey) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if got, want := s.Repository, identity.RepoIDFromPublic(pub); got != want {
		return fmt.Errorf("%w: repository %q does not match key %q", ErrInvalidSnapshot, got, want)
	}
	return s.Verify(pub)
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
			return fmt.Errorf("%w: artifact %d: %v", ErrInvalidSnapshot, i, err)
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
	if a.Role != RoleBase && a.Role != RoleDelta {
		return fmt.Errorf("role %q", a.Role)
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
	if len(a.Prerequisites) > MaxPrerequisites {
		return fmt.Errorf("%d prerequisites exceeds limit %d", len(a.Prerequisites), MaxPrerequisites)
	}
	for _, p := range a.Prerequisites {
		if !refs.ValidOID(p) {
			return fmt.Errorf("prerequisite %q is not an object id", p)
		}
	}
	return nil
}
