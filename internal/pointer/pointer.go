// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package pointer resolves the mutable indirection that maps a repository ID to
// a signed snapshot plus the peers that serve its artifacts.
//
// The pointer is the only mutable object in the protocol; the snapshot and every
// artifact it names are immutable. MVP resolves pointers from the local
// filesystem; HTTP and BEP-44/46 DHT resolvers implement the same interface.
package pointer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Format is the pointer schema version produced by this implementation.
const Format = 1

// MaxPointerBytes bounds a pointer document read from an untrusted source.
const MaxPointerBytes = 1 << 20

// MaxPeers bounds the peer list. MaxTrackers bounds the announce URLs, and
// MaxArtifacts bounds the artifact links, so a hostile pointer cannot make a
// consumer allocate unboundedly; it matches the snapshot's own artifact ceiling.
const (
	MaxPeers     = 64
	MaxTrackers  = 32
	MaxArtifacts = 4096
)

var (
	// ErrBadPointer reports a malformed or unsupported pointer document.
	ErrBadPointer = errors.New("invalid pointer")
)

// ArtifactLink locates the metainfo bytes for one artifact. The snapshot
// remains authoritative for what the artifact must hash to; these locations are
// hints and are verified after reading.
type ArtifactLink struct {
	InfoHash string `json:"infoHash"`
	Torrent  string `json:"torrent"`
}

// Pointer is the mutable record consumers resolve first.
type Pointer struct {
	Format         int            `json:"format"`
	Repository     string         `json:"repository"`
	Sequence       int64          `json:"sequence"`
	Snapshot       string         `json:"snapshot"`
	SnapshotSHA256 string         `json:"snapshotSha256"`
	Artifacts      []ArtifactLink `json:"artifacts"`
	Peers          []string       `json:"peers"`
	// Trackers are announce URL tiers (BEP 12) the publisher chose. Like peers,
	// they are availability hints: a tracker decides where bytes can be found,
	// never what a client accepts.
	Trackers [][]string `json:"trackers,omitempty"`
}

// Parse strictly decodes a pointer document.
func Parse(data []byte) (*Pointer, error) {
	p, err := decodePointer(data)
	if err != nil {
		return nil, err
	}
	if err := validatePointer(p); err != nil {
		return nil, err
	}
	return p, nil
}

// decodePointer strictly decodes the pointer document, rejecting unknown fields
// and trailing data.
func decodePointer(data []byte) (*Pointer, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: pointer is empty", ErrBadPointer)
	}
	if len(data) > MaxPointerBytes {
		return nil, fmt.Errorf("%w: pointer is %d bytes, limit is %d", ErrBadPointer, len(data), MaxPointerBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Pointer
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPointer, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: trailing data after pointer object", ErrBadPointer)
	}
	return &p, nil
}

// validatePointer enforces the pointer invariants a resolver relies on.
func validatePointer(p *Pointer) error {
	if p.Format != Format {
		return fmt.Errorf("%w: format %d, this build supports %d", ErrBadPointer, p.Format, Format)
	}
	if p.Sequence < 1 {
		return fmt.Errorf("%w: sequence %d must be positive", ErrBadPointer, p.Sequence)
	}
	if p.Snapshot == "" {
		return fmt.Errorf("%w: snapshot location is empty", ErrBadPointer)
	}
	if err := validateSnapshotSHA256(p.SnapshotSHA256); err != nil {
		return err
	}
	if len(p.Peers) > MaxPeers {
		return fmt.Errorf("%w: %d peers exceeds limit %d", ErrBadPointer, len(p.Peers), MaxPeers)
	}
	if len(p.Trackers) > MaxTrackers {
		return fmt.Errorf("%w: %d tracker tiers exceeds limit %d", ErrBadPointer, len(p.Trackers), MaxTrackers)
	}
	for i, tier := range p.Trackers {
		if len(tier) == 0 {
			return fmt.Errorf("%w: tracker tier %d is empty", ErrBadPointer, i)
		}
		if len(p.Trackers)+len(tier) > MaxTrackers*MaxTrackers {
			return fmt.Errorf("%w: tracker tier %d is unreasonably large", ErrBadPointer, i)
		}
	}
	if len(p.Artifacts) == 0 {
		return fmt.Errorf("%w: pointer lists no artifacts", ErrBadPointer)
	}
	if len(p.Artifacts) > MaxArtifacts {
		return fmt.Errorf("%w: %d artifacts exceeds limit %d", ErrBadPointer, len(p.Artifacts), MaxArtifacts)
	}
	return validateArtifactLinks(p.Artifacts)
}

// validateSnapshotSHA256 checks the digest field's shape when the pointer names
// one. It is optional - magnet and DHT locators have no digest to carry - but a
// present digest is a promise the consumer will hold the snapshot to, so a
// malformed one is refused here rather than silently never compared.
func validateSnapshotSHA256(digest string) error {
	if digest == "" {
		return nil
	}
	if len(digest) != 64 {
		return fmt.Errorf("%w: snapshotSha256 is %d characters, want 64 hex", ErrBadPointer, len(digest))
	}
	for _, c := range digest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: snapshotSha256 %q is not 64 lowercase hex", ErrBadPointer, digest)
		}
	}
	return nil
}

func validateArtifactLinks(links []ArtifactLink) error {
	for i, a := range links {
		if a.InfoHash == "" || a.Torrent == "" {
			return fmt.Errorf("%w: artifact %d lacks an info-hash or torrent location", ErrBadPointer, i)
		}
	}
	return nil
}

// TrackerTiers normalizes configured tracker tiers for a pointer document:
// nil slices become an omitted field, empty tiers are dropped.
func TrackerTiers(tiers [][]string) [][]string {
	out := make([][]string, 0, len(tiers))
	for _, tier := range tiers {
		if len(tier) > 0 {
			out = append(out, tier)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Snapshot is what a resolver hands to the fetch stage: the raw signed bytes and
// the peers that serve the artifacts, plus a reader for artifact metainfo.
type Snapshot struct {
	// Bytes are the raw snapshot document as published (must be verified).
	Bytes []byte
	// Peers are explicit peer addresses advertising the artifacts.
	Peers []string
	// Trackers are the announce URLs the locator carries (a pointer file only).
	Trackers [][]string
	// Cached reports that the bytes came from a local cache because the
	// resolver could not reach the publisher. It is never a freshness claim:
	// the signature and sequence checks still run.
	Cached bool
	// SnapshotSHA256 is the digest of Bytes that the locator promised, when the
	// locator carries one (a pointer file does; a magnet or a DHT item binds its
	// bytes by piece hashes instead). It is a locator claim, so it is checked
	// after the signature verifies, never instead of it.
	SnapshotSHA256 string
}

// Resolver resolves a repository pointer to raw snapshot bytes and peers.
type Resolver interface {
	// Resolve returns the published snapshot bytes and the peers serving them.
	Resolve(ctx context.Context) (Snapshot, error)
}

// FileResolver reads a pointer file and the snapshot it references, both
// relative to the pointer's directory.
type FileResolver struct {
	// Path is the pointer file location.
	Path string
}

// Resolve reads the pointer and the snapshot it names.
func (r FileResolver) Resolve(_ context.Context) (Snapshot, error) {
	data, err := readBoundedPointer(r.Path)
	if err != nil {
		return Snapshot{}, err
	}
	p, err := Parse(data)
	if err != nil {
		return Snapshot{}, err
	}
	resolved, err := resolveLocal(r.Path, p.Snapshot)
	if err != nil {
		return Snapshot{}, err
	}
	snapshotBytes, err := readBoundedPointer(resolved)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Bytes: snapshotBytes, Peers: p.Peers, Trackers: p.Trackers, SnapshotSHA256: p.SnapshotSHA256}, nil
}

// MetainfoFor returns the metainfo bytes this pointer links for infoHash. The
// bytes are untrusted hints: the signed snapshot stays authoritative.
func (r FileResolver) MetainfoFor(_ context.Context, infoHash string) ([]byte, error) {
	return ReadArtifactMetainfo(r.Path, infoHash)
}

// ReadArtifactMetainfo reads the metainfo bytes a pointer file links for the
// given info-hash. The result is untrusted and must be validated by the caller.
func ReadArtifactMetainfo(pointerPath, infoHash string) ([]byte, error) {
	data, err := readBoundedPointer(pointerPath)
	if err != nil {
		return nil, err
	}
	p, err := Parse(data)
	if err != nil {
		return nil, err
	}
	for _, link := range p.Artifacts {
		if link.InfoHash != infoHash {
			continue
		}
		resolved, err := resolveLocal(pointerPath, link.Torrent)
		if err != nil {
			return nil, err
		}
		return readBoundedPointer(resolved)
	}
	return nil, fmt.Errorf("%w: pointer does not list artifact %s", ErrBadPointer, infoHash)
}

// resolveLocal resolves a pointer-relative location. Absolute locations are
// allowed because a local pointer may legitimately reference artifacts outside
// its own directory; everything read is verified against the signature and the
// signed digests, so a hostile location cannot inject content. Relative
// locations may not escape the pointer's directory.
func resolveLocal(pointerPath, location string) (string, error) {
	if filepath.IsAbs(location) {
		return location, nil
	}
	dir := filepath.Dir(pointerPath)
	joined := filepath.Join(dir, location)
	rel, err := filepath.Rel(dir, joined)
	if err != nil {
		return "", fmt.Errorf("%w: resolving %q: %v", ErrBadPointer, location, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q escapes the pointer directory", ErrBadPointer, location)
	}
	return joined, nil
}

// ReadFile reads and validates one pointer document.
//
// It exists for the callers that must learn a repository ID from a pointer without
// resolving it: a clone records `follow:` in front of the locator it was given, and a
// pointer file names the repository in its `repository` field.
func ReadFile(path string) (*Pointer, error) {
	data, err := readBoundedPointer(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func readBoundedPointer(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if info.Size() > MaxPointerBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, limit is %d", ErrBadPointer, path, info.Size(), MaxPointerBytes)
	}
	return os.ReadFile(path)
}
