// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package snapshot

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/identity"
)

const (
	testOID    = "aad5f85cd467a535aa55453beba2480add668f44"
	testOID2   = "7ca247b295a202e88f882c41e4b8e70a4d1effd5"
	testSeq1   = int64(1)
	testDigest = "0566b8c56ea26c43633a6c441169aaf8f47920f6e52e4ecc0a55c1869dc60cce"
	testIH     = "37cda9831fd39558a8048fbb69d0f09fe8639bf4"
)

func newKey(t *testing.T) *identity.Key {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func newSnapshot(t *testing.T, key *identity.Key) *Snapshot {
	t.Helper()
	format := Format
	var publicKey string
	if key.PostQuantum() {
		publicKey = base64.StdEncoding.EncodeToString(key.MLDSAPublicKey().Bytes())
	} else {
		format = LegacyFormat
	}
	return &Snapshot{
		Format:       format,
		Repository:   key.ID(),
		Sequence:     1,
		ObjectFormat: ObjectFormatSHA1,
		Head:         Head{Ref: "refs/heads/main", OID: testOID},
		Refs: map[string]string{
			"refs/heads/main": testOID,
			"refs/tags/v1":    testOID2,
		},
		Artifacts: []Artifact{{
			Kind:          KindGitPack,
			Role:          RoleBase,
			InfoHash:      testIH,
			SHA256:        testDigest,
			Size:          4096,
			CreationToken: 1,
		}},
		Previous:    nil,
		Upstream:    nil,
		PublishedAt: "2026-11-27T00:00:00Z",
		Extensions:  map[string]json.RawMessage{},
		PublicKey:   publicKey,
	}
}

func signedSnapshot(t *testing.T) (*Snapshot, *identity.Key) {
	t.Helper()
	key := newKey(t)
	s := newSnapshot(t, key)
	if err := s.Validate(); err != nil {
		t.Fatalf("fresh snapshot invalid: %v", err)
	}
	if err := s.Sign(key); err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s, key
}

func TestSignVerifyRoundTrip(t *testing.T) {
	s, _ := signedSnapshot(t)
	if err := s.ValidateForRepository(); err != nil {
		t.Fatalf("ValidateForRepository: %v", err)
	}
}

func TestCanonicalBytesDeterministic(t *testing.T) {
	key := newKey(t)
	a := newSnapshot(t, key)
	// Same logical content, different map insertion order.
	b := newSnapshot(t, key)
	b.Refs = map[string]string{
		"refs/tags/v1":    testOID2,
		"refs/heads/main": testOID,
	}
	ca, err := a.CanonicalBytes()
	if err != nil {
		t.Fatalf("canonical a: %v", err)
	}
	cb, err := b.CanonicalBytes()
	if err != nil {
		t.Fatalf("canonical b: %v", err)
	}
	if !bytes.Equal(ca, cb) {
		t.Fatalf("canonical bytes differ by map order:\n%s\n%s", ca, cb)
	}
	if !bytes.HasPrefix(ca, []byte(signingDomain)) {
		t.Fatal("canonical bytes lack the signing domain prefix")
	}
	da, err := a.Digest()
	if err != nil {
		t.Fatalf("digest a: %v", err)
	}
	db, err := b.Digest()
	if err != nil {
		t.Fatalf("digest b: %v", err)
	}
	if da != db {
		t.Fatalf("digest differs by map order: %s vs %s", da, db)
	}
}

func TestCanonicalBytesIgnoresSignatureField(t *testing.T) {
	s, key := signedSnapshot(t)
	before, err := s.CanonicalBytes()
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if err := s.Sign(key); err != nil {
		t.Fatalf("re-sign: %v", err)
	}
	after, err := s.CanonicalBytes()
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("canonical bytes changed after re-signing")
	}
}

func TestDecodeEncodeRoundTrip(t *testing.T) {
	s, _ := signedSnapshot(t)
	data, err := s.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := got.ValidateForRepository(); err != nil {
		t.Fatalf("decoded snapshot failed validation: %v", err)
	}
	if got.Signature != s.Signature {
		t.Fatal("signature lost in round trip")
	}
}

func TestDecodeRejectsUnknownTopLevelField(t *testing.T) {
	s, _ := signedSnapshot(t)
	var raw map[string]any
	data, err := s.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw["smuggled"] = "value"
	mutated, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := Decode(mutated); err == nil {
		t.Fatal("Decode accepted an unknown top-level field")
	}
}

func TestDecodeRejectsOversizedInput(t *testing.T) {
	data := make([]byte, MaxSnapshotBytes+1)
	if _, err := Decode(data); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("Decode oversized error = %v, want ErrInvalidSnapshot", err)
	}
}

func TestVerifyRejectsTampering(t *testing.T) {
	mutate := func(s *Snapshot) {
		s.Refs["refs/heads/main"] = testOID2
		s.Head.OID = testOID2
	}
	tests := []struct {
		name   string
		mutate func(*Snapshot)
	}{
		{"ref oid", mutate},
		{"sequence", func(s *Snapshot) { s.Sequence++ }},
		{"repository", func(s *Snapshot) { s.Repository = newTestID(t) }},
		{"publishedAt", func(s *Snapshot) { s.PublishedAt = "2026-11-28T00:00:00Z" }},
		{"upstream", func(s *Snapshot) { u := newTestID(t); s.Upstream = &u }},
		{"previous", func(s *Snapshot) { p := testDigest; s.Previous = &p }},
		{"artifact size", func(s *Snapshot) { s.Artifacts[0].Size++ }},
		{"artifact sha256", func(s *Snapshot) { s.Artifacts[0].SHA256 = strings.Repeat("0", 64) }},
		{"dropped artifact", func(s *Snapshot) { s.Artifacts = append(s.Artifacts, s.Artifacts[0]) }},
		{"dropped signature", func(s *Snapshot) { s.Signature = "" }},
		{"signature garbage", func(s *Snapshot) { s.Signature = "not base64 !!" }},
		{"signature truncated", func(s *Snapshot) { s.Signature = base64.StdEncoding.EncodeToString([]byte("short")) }},
		{"public key", func(s *Snapshot) {
			s.PublicKey = base64.StdEncoding.EncodeToString(newKey(t).MLDSAPublicKey().Bytes())
		}},
		{"malformed public key", func(s *Snapshot) { s.PublicKey = "not base64 !!" }},
		{"extension", func(s *Snapshot) { s.Extensions["x"] = json.RawMessage(`{"a":1}`) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := signedSnapshot(t)
			tt.mutate(s)
			if err := s.ValidateForRepository(); err == nil {
				t.Fatalf("ValidateForRepository accepted tampered snapshot (%s)", tt.name)
			}
		})
	}
}

func TestValidateForRepositoryRejectsWrongKey(t *testing.T) {
	s, _ := signedSnapshot(t)
	s.PublicKey = base64.StdEncoding.EncodeToString(newKey(t).MLDSAPublicKey().Bytes())
	if err := s.ValidateForRepository(); err == nil {
		t.Fatal("ValidateForRepository accepted a snapshot signed by another key")
	}
}

func TestSignerCannotForgeAnotherRepository(t *testing.T) {
	// An attacker holds a valid key but claims someone else's repository ID.
	victim := newKey(t)
	attacker := newKey(t)
	s := newSnapshot(t, attacker)
	s.Repository = victim.ID()
	if err := s.Sign(attacker); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := s.ValidateForRepository(); err == nil {
		t.Fatal("snapshot claiming another repository ID validated")
	}
}

func TestLegacySnapshotRequiresExplicitOptIn(t *testing.T) {
	key, err := identity.GenerateLegacy()
	if err != nil {
		t.Fatal(err)
	}
	s := newSnapshot(t, key)
	if s.Format != LegacyFormat || s.PublicKey != "" {
		t.Fatalf("legacy fixture format=%d publicKey=%q", s.Format, s.PublicKey)
	}
	canonical, err := s.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(canonical, []byte(legacySigningDomain)) || bytes.Contains(canonical, []byte("publicKey")) {
		t.Fatalf("legacy canonical encoding changed: %q", canonical)
	}
	if err := s.Sign(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAllowLegacy, "")
	if err := s.ValidateForRepository(); !errors.Is(err, ErrLegacyAuthentication) {
		t.Fatalf("legacy default error = %v, want ErrLegacyAuthentication", err)
	}
	t.Setenv(EnvAllowLegacy, "1")
	if err := s.ValidateForRepository(); err != nil {
		t.Fatalf("legacy opt-in verification: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Snapshot)
	}{
		{"format zero", func(s *Snapshot) { s.Format = 0 }},
		{"format future", func(s *Snapshot) { s.Format = 99 }},
		{"object format sha256", func(s *Snapshot) { s.ObjectFormat = "sha256" }},
		{"empty repository", func(s *Snapshot) { s.Repository = "" }},
		{"sequence zero", func(s *Snapshot) { s.Sequence = 0 }},
		{"negative sequence", func(s *Snapshot) { s.Sequence = -3 }},
		{"empty refs", func(s *Snapshot) { s.Refs = map[string]string{} }},
		{"private ref", func(s *Snapshot) {
			s.Refs["refs/notes/commits"] = testOID
		}},
		{"remotes ref", func(s *Snapshot) {
			s.Refs["refs/remotes/origin/main"] = testOID
		}},
		{"head not in refs", func(s *Snapshot) { s.Head.Ref = "refs/heads/other" }},
		{"head oid mismatch", func(s *Snapshot) { s.Head.OID = testOID2 }},
		{"uppercase oid", func(s *Snapshot) {
			s.Refs["refs/heads/main"] = strings.ToUpper(testOID)
			s.Head.OID = strings.ToUpper(testOID)
		}},
		{"no artifacts", func(s *Snapshot) { s.Artifacts = nil }},
		{"bad artifact kind", func(s *Snapshot) { s.Artifacts[0].Kind = "tarball" }},
		{"bad artifact role", func(s *Snapshot) { s.Artifacts[0].Role = "checkpoint" }},
		{"bad info hash", func(s *Snapshot) { s.Artifacts[0].InfoHash = "abc" }},
		{"bad sha256", func(s *Snapshot) { s.Artifacts[0].SHA256 = "abc" }},
		{"zero size", func(s *Snapshot) { s.Artifacts[0].Size = 0 }},
		{"negative token", func(s *Snapshot) { s.Artifacts[0].CreationToken = -1 }},
		{"duplicate info hash", func(s *Snapshot) {
			dup := s.Artifacts[0]
			s.Artifacts = append(s.Artifacts, dup)
		}},
		{"too many artifacts", func(s *Snapshot) {
			s.Artifacts = make([]Artifact, MaxArtifacts+1)
			for i := range s.Artifacts {
				s.Artifacts[i] = Artifact{
					Kind: KindGitPack, Role: RoleBase,
					InfoHash: strings.Repeat("0", 40), SHA256: testDigest, Size: 1,
				}
			}
		}},
		{"bad publishedAt", func(s *Snapshot) { s.PublishedAt = "yesterday" }},
		{"bad previous", func(s *Snapshot) { p := "xyz"; s.Previous = &p }},
		{"bad upstream", func(s *Snapshot) { u := "got9nope"; s.Upstream = &u }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := newKey(t)
			s := newSnapshot(t, key)
			tt.mutate(s)
			if err := s.Validate(); err == nil {
				t.Fatalf("Validate accepted invalid snapshot (%s)", tt.name)
			}
		})
	}
}

func TestDeltaArtifactsAreRejected(t *testing.T) {
	// Decision (plan.md §1.2 item 3): snapshot v1 carries full chunks only.
	// The delta role was declared but never implemented; it is refused loudly
	// instead of being half-honoured, so a delta-emitting publisher fails at
	// verification with the reason rather than at download with a generic one.
	key := newKey(t)
	s := newSnapshot(t, key)
	s.Artifacts[0].Role = "delta"
	err := s.Validate()
	if err == nil {
		t.Fatal("Validate accepted a delta artifact")
	}
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("delta refusal is not ErrUnsupported:\n%v", err)
	}
	if !strings.Contains(err.Error(), "full chunks only") {
		t.Fatalf("delta refusal does not state the decision:\n%v", err)
	}
}

func TestSnapshotCarryingPrerequisitesIsRefused(t *testing.T) {
	// The prerequisite list belonged to the dropped delta design and was
	// removed from the schema with it: a snapshot that still carries the key
	// must be refused, never silently ignored.
	key := newKey(t)
	s := newSnapshot(t, key)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	artifacts, ok := m["artifacts"].([]any)
	if !ok || len(artifacts) == 0 {
		t.Fatalf("snapshot has no artifacts: %s", data)
	}
	first, ok := artifacts[0].(map[string]any)
	if !ok {
		t.Fatalf("artifact is not an object: %v", artifacts[0])
	}
	first["prerequisites"] = []any{}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if _, err := Decode(raw); err == nil {
		t.Fatal("Decode accepted a snapshot carrying the removed prerequisites field")
	}
}

func TestArtifactByInfoHash(t *testing.T) {
	s, _ := signedSnapshot(t)
	if a, ok := s.ArtifactByInfoHash(testIH); !ok || a.Role != RoleBase {
		t.Fatalf("ArtifactByInfoHash(%q) = %+v, %v", testIH, a, ok)
	}
	if _, ok := s.ArtifactByInfoHash(strings.Repeat("f", 40)); ok {
		t.Fatal("ArtifactByInfoHash returned an artifact for an unknown info-hash")
	}
}

func TestDigestUsesUnverifiedContent(t *testing.T) {
	// Digest must be computable for rollback bookkeeping before signature
	// verification completes; it is an identity, not a security check.
	s, _ := signedSnapshot(t)
	s.Signature = ""
	d1, err := s.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	s.Sequence++
	d2, err := s.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	if d1 == d2 {
		t.Fatal("digest did not change with content")
	}
}

func newTestID(t *testing.T) string {
	t.Helper()
	return newKey(t).ID()
}
