// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package packed renders a publication as the shortest locator that still
// verifies: one line a person can paste into a chat message.
//
// A pointer file cannot be shared off-host — it names local paths — and its JSON
// is 480-odd bytes, of which compressible markup is most. Everything a remote
// consumer needs is smaller than the markup that describes it: the repository
// identity payload (80 bytes for got2, 32 for legacy got1), the sequence (1-9
// bytes), the snapshot info-hash (20 bytes) and the peers to ask (7 bytes each).
// This package encodes exactly that, then base64urls it, so a got2 publication
// fits in about 160 characters instead of hundreds as JSON or a magnet link.
//
// Nothing here is a trust root. A packed link names bytes and peers; the snapshot
// signature, the sequence rule and the signed digests still decide what is
// accepted, and this package produces an ordinary magnet link so the consumer runs
// the magnet path rather than a second copy of the verification pipeline.
package packed

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"

	"crypto/ed25519"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/torrentx"
)

const (
	// Prefix introduces a got2 packed publication. LegacyPrefix remains readable
	// so old pinned links retain their original encoding.
	Prefix       = "gotp2:"
	LegacyPrefix = "gotp1:"
	// Format is the wire format this build writes for got2 identities.
	Format       = 2
	LegacyFormat = 1
	// MaxBytes bounds a link read from an untrusted source. A full peer list of 64
	// DNS names is under 1 KiB, so anything larger is not one of ours.
	MaxBytes = 2048
	// MaxPeers bounds the peer list, matching the pointer and magnet limits.
	MaxPeers = magnet.MaxPeers
)

// HasPrefix reports whether text starts with a supported packed-link prefix.
func HasPrefix(s string) bool {
	return strings.HasPrefix(s, Prefix) || strings.HasPrefix(s, LegacyPrefix)
}

// Peer kinds in the wire format. A DNS name is carried verbatim because that is
// what some people share; an IP literal is carried as bytes because hex or dotted
// text for a 16-byte address is pure overhead.
const (
	kindName = 0
	kindIPv4 = 4
	kindIPv6 = 6
)

// ErrBadLink reports a malformed or unsupported packed link.
var ErrBadLink = errors.New("invalid packed link")

// Link is one publication, reduced to what a consumer cannot derive: identity,
// the sequence it pins, the snapshot it must fetch, and where to ask for it.
type Link struct {
	// RepositoryID is the complete got1 or got2 identity. For got2 this includes
	// the ML-DSA-87 key commitment, not merely the BEP-44 discovery key.
	RepositoryID string
	// Sequence is the snapshot sequence this link pins.
	Sequence int64
	// SnapshotInfoHash is the v1 info-hash of the snapshot torrent, lowercase hex.
	SnapshotInfoHash string
	// Peers are validated "host:port" hints; they decide who to ask, nothing more.
	Peers []string
}

// Repository is the repository ID the locator encodes.
func (l Link) Repository() string { return l.RepositoryID }

// Name is the snapshot torrent's file name, which is how the magnet path learns
// the repository and the sequence it must find.
func (l Link) Name() string { return magnet.SnapshotName(l.Repository(), l.Sequence) }

// String renders the link. Round-tripping a parsed link is stable.
func (l Link) String() (string, error) {
	body, err := l.marshal()
	if err != nil {
		return "", err
	}
	prefix := Prefix
	if body[0] == LegacyFormat {
		prefix = LegacyPrefix
	}
	return prefix + base64.RawURLEncoding.EncodeToString(body), nil
}

// Magnet renders the equivalent magnet link. The packed form is a shorter
// encoding of the same four facts, so a consumer that understands v1 magnets
// already knows how to fetch and verify it.
func (l Link) Magnet() (string, error) {
	// Neither packed format carries a tracker field; the magnet equivalent stays
	// trackerless even when the locator came with peers. Trackers travel in the
	// metainfo, the pointer and plain magnets.
	link, err := magnet.New(l.SnapshotInfoHash, l.Name(), 0, l.Peers, nil)
	if err != nil {
		return "", err
	}
	return link.String(), nil
}

// Parse decodes a packed link, rejecting anything malformed, unsupported or
// carrying trailing bytes.
func Parse(uri string) (Link, error) {
	if len(uri) > MaxBytes {
		return Link{}, fmt.Errorf("%w: link is %d bytes, limit is %d", ErrBadLink, len(uri), MaxBytes)
	}
	trimmed := strings.TrimSpace(uri)
	prefix := Prefix
	if strings.HasPrefix(trimmed, LegacyPrefix) {
		prefix = LegacyPrefix
	} else if !strings.HasPrefix(trimmed, Prefix) {
		return Link{}, fmt.Errorf("%w: %q does not start with %q or %q", ErrBadLink, trimmed, Prefix, LegacyPrefix)
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(trimmed, prefix))
	if err != nil {
		return Link{}, fmt.Errorf("%w: %v", ErrBadLink, err)
	}
	wantVersion := byte(Format)
	if prefix == LegacyPrefix {
		wantVersion = LegacyFormat
	}
	link, err := unmarshal(body, wantVersion)
	if err != nil {
		return Link{}, err
	}
	if err := validate(link); err != nil {
		return Link{}, err
	}
	return link, nil
}

// validate enforces the invariants a consumer relies on before it opens a socket.
func validate(l Link) error {
	if _, err := identity.RepoIDPayload(l.RepositoryID); err != nil {
		return fmt.Errorf("%w: %v", ErrBadLink, err)
	}
	if l.Sequence < 1 {
		return fmt.Errorf("%w: sequence %d must be positive", ErrBadLink, l.Sequence)
	}
	if len(l.SnapshotInfoHash) != 40 {
		return fmt.Errorf("%w: snapshot info-hash is %d characters, want 40", ErrBadLink, len(l.SnapshotInfoHash))
	}
	if _, err := hex.DecodeString(l.SnapshotInfoHash); err != nil {
		return fmt.Errorf("%w: snapshot info-hash %q: %v", ErrBadLink, l.SnapshotInfoHash, err)
	}
	if len(l.Peers) > MaxPeers {
		return fmt.Errorf("%w: %d peers exceeds limit %d", ErrBadLink, len(l.Peers), MaxPeers)
	}
	for _, peer := range l.Peers {
		if _, err := torrentx.PeerAddr(peer); err != nil {
			return fmt.Errorf("%w: %s %q: %v", ErrBadLink, "peer", peer, err)
		}
	}
	return nil
}

// marshal encodes version, identity payload, varint sequence, info-hash,
// peer count, then one entry per peer.
func (l Link) marshal() ([]byte, error) {
	if err := validate(l); err != nil {
		return nil, err
	}
	payload, err := identity.RepoIDPayload(l.RepositoryID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadLink, err)
	}
	hash, err := hex.DecodeString(l.SnapshotInfoHash)
	if err != nil {
		return nil, fmt.Errorf("%w: snapshot info-hash %q: %v", ErrBadLink, l.SnapshotInfoHash, err)
	}
	out := make([]byte, 0, len(payload)+len(hash)+8+len(l.Peers)*8)
	version := byte(Format)
	if len(payload) == ed25519.PublicKeySize {
		version = LegacyFormat
	}
	out = append(out, version)
	out = append(out, payload...)
	out = binary.AppendUvarint(out, uint64(l.Sequence))
	out = append(out, hash...)
	out = binary.AppendUvarint(out, uint64(len(l.Peers)))
	for _, peer := range l.Peers {
		encoded, err := marshalPeer(peer)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded...)
	}
	return out, nil
}

// marshalPeer encodes one peer: a kind byte, the address bytes, then the port.
func marshalPeer(peer string) ([]byte, error) {
	host, port, err := net.SplitHostPort(peer)
	if err != nil {
		return nil, fmt.Errorf("%w: peer %q: %v", ErrBadLink, peer, err)
	}
	value, err := net.LookupPort("tcp", port)
	if err != nil || value < 1 || value > math.MaxUint16 {
		return nil, fmt.Errorf("%w: peer %q has no usable port", ErrBadLink, peer)
	}
	out := make([]byte, 0, 1+len(host)+2)
	switch {
	case net.ParseIP(host) == nil:
		if len(host) > math.MaxUint8 {
			return nil, fmt.Errorf("%w: peer name %q is too long", ErrBadLink, host)
		}
		out = append(out, kindName, byte(len(host)))
		out = append(out, host...)
	default:
		ip := net.ParseIP(host)
		if v4 := ip.To4(); v4 != nil {
			out = append(out, kindIPv4)
			out = append(out, v4...)
		} else {
			out = append(out, kindIPv6)
			out = append(out, ip.To16()...)
		}
	}
	return binary.BigEndian.AppendUint16(out, uint16(value)), nil
}

// unmarshal decodes the wire format, refusing to read past the end of the buffer. It
// is split in two because the fixed head (version, key, sequence, info-hash) and the
// peer list fail for different reasons and are worth reporting separately.
func unmarshal(data []byte, wantVersion byte) (Link, error) {
	rest := data
	head, err := unmarshalHead(&rest, wantVersion)
	if err != nil {
		return Link{}, err
	}
	peers, err := unmarshalPeers(&rest)
	if err != nil {
		return Link{}, err
	}
	if len(rest) != 0 {
		return Link{}, fmt.Errorf("%w: %d trailing bytes", ErrBadLink, len(rest))
	}
	head.Peers = peers
	return head, nil
}

// unmarshalHead reads everything before the peer list.
func unmarshalHead(rest *[]byte, wantVersion byte) (Link, error) {
	version, err := takeBytes(rest, 1)
	if err != nil {
		return Link{}, err
	}
	if version[0] != wantVersion {
		return Link{}, fmt.Errorf("%w: format %d does not match link prefix (want %d)", ErrBadLink, version[0], wantVersion)
	}
	identitySize := identity.V2IDPayloadSize
	if version[0] == LegacyFormat {
		identitySize = ed25519.PublicKeySize
	}
	payload, err := takeBytes(rest, identitySize)
	if err != nil {
		return Link{}, err
	}
	repository, err := identity.RepoIDFromPayload(payload)
	if err != nil {
		return Link{}, err
	}
	sequence, err := takeUvarint(rest)
	if err != nil {
		return Link{}, err
	}
	hash, err := takeBytes(rest, 20)
	if err != nil {
		return Link{}, err
	}
	return Link{
		RepositoryID:     repository,
		Sequence:         int64(sequence),
		SnapshotInfoHash: hex.EncodeToString(hash),
	}, nil
}

// unmarshalPeers reads the peer count and the entries that follow it.
func unmarshalPeers(rest *[]byte) ([]string, error) {
	count, err := takeUvarint(rest)
	if err != nil {
		return nil, err
	}
	if count > MaxPeers {
		return nil, fmt.Errorf("%w: %d peers exceeds limit %d", ErrBadLink, count, MaxPeers)
	}
	peers := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		peer, peerErr := unmarshalPeer(rest)
		if peerErr != nil {
			return nil, peerErr
		}
		peers = append(peers, peer)
	}
	return peers, nil
}

// takeBytes consumes n bytes from the front of rest.
func takeBytes(rest *[]byte, n int) ([]byte, error) {
	if n < 0 || len(*rest) < n {
		return nil, fmt.Errorf("%w: truncated", ErrBadLink)
	}
	out := (*rest)[:n]
	*rest = (*rest)[n:]
	return out, nil
}

// unmarshalPeer reads one peer entry from the front of rest.
func unmarshalPeer(rest *[]byte) (string, error) {
	if len(*rest) < 1 {
		return "", fmt.Errorf("%w: truncated before peer kind", ErrBadLink)
	}
	kind := (*rest)[0]
	*rest = (*rest)[1:]
	var host string
	switch kind {
	case kindName:
		if len(*rest) < 1 {
			return "", fmt.Errorf("%w: truncated before peer name", ErrBadLink)
		}
		size := int((*rest)[0])
		*rest = (*rest)[1:]
		if len(*rest) < size {
			return "", fmt.Errorf("%w: truncated inside peer name", ErrBadLink)
		}
		host = string((*rest)[:size])
		*rest = (*rest)[size:]
	case kindIPv4, kindIPv6:
		size := net.IPv4len
		if kind == kindIPv6 {
			size = net.IPv6len
		}
		if len(*rest) < size {
			return "", fmt.Errorf("%w: truncated inside peer address", ErrBadLink)
		}
		host = net.IP((*rest)[:size]).String()
		*rest = (*rest)[size:]
	default:
		return "", fmt.Errorf("%w: unknown peer kind %d", ErrBadLink, kind)
	}
	if len(*rest) < 2 {
		return "", fmt.Errorf("%w: truncated before peer port", ErrBadLink)
	}
	port := binary.BigEndian.Uint16((*rest)[:2])
	*rest = (*rest)[2:]
	if port == 0 {
		return "", fmt.Errorf("%w: peer port 0 names no listener", ErrBadLink)
	}
	return net.JoinHostPort(host, fmt.Sprint(port)), nil
}

// takeUvarint reads one unsigned varint from the front of rest.
func takeUvarint(rest *[]byte) (uint64, error) {
	value, size := binary.Uvarint(*rest)
	if size <= 0 {
		return 0, fmt.Errorf("%w: malformed varint", ErrBadLink)
	}
	*rest = (*rest)[size:]
	return value, nil
}
