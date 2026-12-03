// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package magnet implements magnet v1 (docs/plan.md §3.2c): the encoding and
// strict parsing of the link that locates a published snapshot by the info-hash
// of the immutable torrent that carries it, plus the resolver that turns such a
// link into verified snapshot bytes.
//
// A magnet is a hint, never a trust root. It supplies an info-hash and peer
// addresses; everything the client accepts is still proven by the snapshot
// signature and the signed digests.
package magnet

import (
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/torrentx"
)

const (
	// Scheme is the URI scheme every link starts with.
	Scheme = "magnet:"
	// Prefix is the scheme plus the query separator.
	Prefix = "magnet:?"
	// SnapshotSuffix ends the torrent name of a published snapshot document.
	SnapshotSuffix = ".snapshot.json"
	// MaxURIBytes bounds a link read from an untrusted source.
	// Sixty-four KiB covers 32 maximally encoded 512-byte tracker URLs plus
	// the snapshot identity and peer hints, while keeping untrusted links bounded.
	MaxURIBytes = 64 << 10
	// MaxPeers bounds the peer hint list, matching the pointer limit.
	MaxPeers = 64
	// btihHexLen and btihBase32Len are the accepted urn:btih payload lengths.
	btihHexLen    = 40
	btihBase32Len = 32
	// BTIHPrefix introduces a v1 info-hash in an xt parameter.
	BTIHPrefix = "urn:btih:"
)

// Parameter names this implementation accepts. Everything else is rejected.
// Tracker hints (tr) are accepted since tracker support: a publisher-chosen
// tracker is a named endpoint the client can announce to, unlike a webseed,
// which would promise a fetch path v1 does not implement.
const (
	paramExactTopic = "xt"
	paramDisplayNm  = "dn"
	paramExactLen   = "xl"
	paramPeer       = "x.pe"
	paramTracker    = "tr"
)

// MaxTrackers bounds the tr hint list, matching the pointer limit.
const MaxTrackers = 32

var (
	// ErrBadMagnet reports a link this build refuses to act on.
	ErrBadMagnet = errors.New("invalid magnet link")
)

// Link is a parsed magnet v1 URI.
type Link struct {
	// SnapshotInfoHash is the v1 info-hash of the snapshot torrent, lowercase hex.
	SnapshotInfoHash string
	// Name is the optional dn parameter: the snapshot torrent's file name.
	Name string
	// Length is the optional xl parameter: the snapshot file's byte length, or
	// 0 when absent.
	Length int64
	// Peers are the x.pe hints, validated and normalised to host:port. They may
	// be empty: a link may name its swarm by info-hash alone and leave the
	// peers to discovery, so a link is usable wherever the DHT is.
	Peers []string
	// Trackers are the tr hints as one announce tier (BEP 12): every URL the
	// link carries, in link order, deduplicated. They may be empty; they are
	// availability hints and never trust inputs.
	Trackers []string
}

// String renders the canonical link. Round-tripping a parsed link is stable.
func (l Link) String() string {
	var b strings.Builder
	b.WriteString(Prefix)
	b.WriteString(paramExactTopic)
	b.WriteString("=")
	b.WriteString(BTIHPrefix)
	b.WriteString(l.SnapshotInfoHash)
	if l.Name != "" {
		b.WriteString("&" + paramDisplayNm + "=" + url.QueryEscape(l.Name))
	}
	if l.Length > 0 {
		b.WriteString("&" + paramExactLen + "=" + strconv.FormatInt(l.Length, 10))
	}
	for _, peer := range l.Peers {
		// Peers are validated IP literals plus ports, so they contain nothing
		// that needs escaping; escaping them would only make the link less
		// readable and less like what other clients emit.
		b.WriteString("&" + paramPeer + "=" + peer)
	}
	for _, tracker := range l.Trackers {
		// Tracker URLs contain reserved characters (?, &), so each is escaped
		// into its own parameter; Parse decodes them back.
		b.WriteString("&" + paramTracker + "=" + url.QueryEscape(tracker))
	}
	return b.String()
}

// New builds a link for a snapshot torrent. Peers and trackers are validated
// exactly as a parsed link's hints are, so a publisher cannot emit an unusable
// link.
func New(snapshotInfoHash, name string, length int64, peers []string, trackers []string) (Link, error) {
	l := Link{SnapshotInfoHash: snapshotInfoHash, Name: name, Length: length}
	if err := validateInfoHash(snapshotInfoHash); err != nil {
		return Link{}, err
	}
	if name != "" {
		if err := validateSnapshotName(name); err != nil {
			return Link{}, err
		}
	}
	if err := validateLength(length); err != nil {
		return Link{}, err
	}
	validated, err := validatePeers(peers)
	if err != nil {
		return Link{}, err
	}
	l.Peers = validated
	flat, err := validateTrackers(trackers)
	if err != nil {
		return Link{}, err
	}
	l.Trackers = flat
	return l, nil
}

// Parse strictly decodes a magnet v1 URI.
func Parse(uri string) (*Link, error) {
	values, err := parseQuery(uri)
	if err != nil {
		return nil, err
	}
	hash, err := singleInfoHash(values)
	if err != nil {
		return nil, err
	}
	name, err := singleName(values)
	if err != nil {
		return nil, err
	}
	length, err := singleLength(values)
	if err != nil {
		return nil, err
	}
	peers, err := validatePeers(values[paramPeer])
	if err != nil {
		return nil, err
	}
	trackers, err := validateTrackers(values[paramTracker])
	if err != nil {
		return nil, err
	}
	return &Link{SnapshotInfoHash: hash, Name: name, Length: length, Peers: peers, Trackers: trackers}, nil
}

// parseQuery bounds the URI, checks the scheme, and rejects parameters this
// build does not implement.
func parseQuery(uri string) (url.Values, error) {
	if len(uri) == 0 {
		return nil, fmt.Errorf("%w: link is empty", ErrBadMagnet)
	}
	if len(uri) > MaxURIBytes {
		return nil, fmt.Errorf("%w: link is %d bytes, limit is %d", ErrBadMagnet, len(uri), MaxURIBytes)
	}
	if !strings.HasPrefix(uri, Prefix) {
		return nil, fmt.Errorf("%w: %q does not start with %q", ErrBadMagnet, uri, Prefix)
	}
	query := uri[len(Prefix):]
	if query == "" {
		return nil, fmt.Errorf("%w: link has no parameters", ErrBadMagnet)
	}
	if err := checkParamNames(query); err != nil {
		return nil, err
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadMagnet, err)
	}
	return values, nil
}

// checkParamNames rejects unknown and duplicate scalar parameters before any
// value is decoded.
func checkParamNames(query string) error {
	seen := make(map[string]int, 4)
	for _, part := range strings.Split(query, "&") {
		if part == "" {
			return fmt.Errorf("%w: empty query parameter", ErrBadMagnet)
		}
		key := part
		if i := strings.IndexByte(part, '='); i >= 0 {
			key = part[:i]
		}
		switch key {
		case paramExactTopic, paramDisplayNm, paramExactLen, paramPeer, paramTracker:
		default:
			return fmt.Errorf("%w: parameter %q is not supported in magnet v1", ErrBadMagnet, key)
		}
		seen[key]++
		if seen[key] > 1 && key != paramPeer && key != paramTracker {
			return fmt.Errorf("%w: parameter %q appears %d times", ErrBadMagnet, key, seen[key])
		}
	}
	if len(seen) == 0 {
		return fmt.Errorf("%w: link has no parameters", ErrBadMagnet)
	}
	return nil
}

// singleInfoHash returns the one urn:btih info-hash as lowercase hex.
func singleInfoHash(values url.Values) (string, error) {
	raw := values[paramExactTopic]
	if len(raw) != 1 {
		return "", fmt.Errorf("%w: expected exactly one %s parameter, found %d", ErrBadMagnet, paramExactTopic, len(raw))
	}
	if !strings.HasPrefix(raw[0], BTIHPrefix) {
		return "", fmt.Errorf("%w: %s %q is not a %s info-hash (v2/urn:btmh links are not supported)",
			ErrBadMagnet, paramExactTopic, raw[0], BTIHPrefix)
	}
	hash, err := decodeInfoHash(strings.TrimPrefix(raw[0], BTIHPrefix))
	if err != nil {
		return "", err
	}
	return hash, nil
}

// decodeInfoHash normalises a 40-hex or 32-base32 info-hash to lowercase hex.
func decodeInfoHash(payload string) (string, error) {
	switch len(payload) {
	case btihHexLen:
		decoded, err := hex.DecodeString(payload)
		if err != nil {
			return "", fmt.Errorf("%w: info-hash %q is not hexadecimal", ErrBadMagnet, payload)
		}
		return hex.EncodeToString(decoded), nil
	case btihBase32Len:
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(payload))
		if err != nil {
			return "", fmt.Errorf("%w: info-hash %q is not base32", ErrBadMagnet, payload)
		}
		if len(decoded) != btihHexLen/2 {
			return "", fmt.Errorf("%w: info-hash %q decodes to %d bytes, want %d",
				ErrBadMagnet, payload, len(decoded), btihHexLen/2)
		}
		return hex.EncodeToString(decoded), nil
	default:
		return "", fmt.Errorf("%w: info-hash %q is %d characters, want %d hex or %d base32",
			ErrBadMagnet, payload, len(payload), btihHexLen, btihBase32Len)
	}
}

// validateInfoHash checks an already-decoded lowercase hex info-hash.
func validateInfoHash(hash string) error {
	if len(hash) != btihHexLen {
		return fmt.Errorf("%w: info-hash %q is %d characters, want %d", ErrBadMagnet, hash, len(hash), btihHexLen)
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return fmt.Errorf("%w: info-hash %q is not hexadecimal", ErrBadMagnet, hash)
	}
	if hash != strings.ToLower(hash) {
		return fmt.Errorf("%w: info-hash %q is not lowercase", ErrBadMagnet, hash)
	}
	return nil
}

// singleName returns the optional dn parameter.
func singleName(values url.Values) (string, error) {
	raw := values[paramDisplayNm]
	if len(raw) == 0 {
		return "", nil
	}
	if raw[0] == "" {
		return "", fmt.Errorf("%w: %s is empty", ErrBadMagnet, paramDisplayNm)
	}
	if err := validateSnapshotName(raw[0]); err != nil {
		return "", err
	}
	return raw[0], nil
}

// validateSnapshotName checks a dn value names a snapshot document.
func validateSnapshotName(name string) error {
	if err := artifact.ValidateName(name); err != nil {
		return fmt.Errorf("%w: %s %q: %v", ErrBadMagnet, paramDisplayNm, name, err)
	}
	if !strings.HasSuffix(name, SnapshotSuffix) {
		return fmt.Errorf("%w: %s %q does not end with %q", ErrBadMagnet, paramDisplayNm, name, SnapshotSuffix)
	}
	if _, _, err := SplitSnapshotName(name); err != nil {
		return err
	}
	return nil
}

// singleLength returns the optional xl parameter, or 0 when absent.
func singleLength(values url.Values) (int64, error) {
	raw := values[paramExactLen]
	if len(raw) == 0 {
		return 0, nil
	}
	length, err := strconv.ParseInt(raw[0], 10, 64)
	if err != nil || length < 1 {
		return 0, fmt.Errorf("%w: %s %q is not a byte count", ErrBadMagnet, paramExactLen, raw[0])
	}
	if err := validateLength(length); err != nil {
		return 0, err
	}
	return length, nil
}

// validateLength bounds an xl value, which can only be a snapshot document.
func validateLength(length int64) error {
	if length == 0 {
		return nil
	}
	if length < 1 || length > snapshot.MaxSnapshotBytes {
		return fmt.Errorf("%w: %s %d is outside 1..%d", ErrBadMagnet, paramExactLen, length, snapshot.MaxSnapshotBytes)
	}
	return nil
}

// validatePeers validates the x.pe hints with the same policy the pointer peer list
// uses — any host another machine is reachable at — and returns them normalised.
// An empty list is accepted: a link may name a swarm by its info-hash alone and
// leave the peers to discovery, which is what makes a peer-less magnet usable
// wherever the DHT is; who to ask is still only ever a hint.
func validatePeers(raw []string) ([]string, error) {
	hints := make([]string, 0, len(raw))
	for _, addr := range raw {
		if addr != "" {
			hints = append(hints, addr)
		}
	}
	if len(hints) > MaxPeers {
		return nil, fmt.Errorf("%w: %d peer hints exceed limit %d", ErrBadMagnet, len(hints), MaxPeers)
	}
	peers := make([]string, 0, len(hints))
	for _, addr := range hints {
		validated, err := torrentx.PeerAddr(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %q: %v", ErrBadMagnet, paramPeer, addr, err)
		}
		peers = append(peers, validated)
	}
	return peers, nil
}

// validateTrackers validates the tr hints with the same policy the publisher
// flag uses: http, https or udp URLs only, bounded in count. An empty list is
// accepted — a link need not carry tr= hints — and duplicates collapse so the
// same URL announced twice through one tier is one announce.
func validateTrackers(raw []string) ([]string, error) {
	hints := make([]string, 0, len(raw))
	for _, url := range raw {
		if url != "" {
			hints = append(hints, url)
		}
	}
	if len(hints) > MaxTrackers {
		return nil, fmt.Errorf("%w: %d tracker hints exceed limit %d", ErrBadMagnet, len(hints), MaxTrackers)
	}
	trackers := make([]string, 0, len(hints))
	seen := make(map[string]bool, len(hints))
	for _, hint := range hints {
		validated, err := torrentx.ValidateTrackerURL(hint)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %q: %v", ErrBadMagnet, paramTracker, hint, err)
		}
		if seen[validated] {
			continue
		}
		seen[validated] = true
		trackers = append(trackers, validated)
	}
	return trackers, nil
}

// SnapshotName is the torrent name and file name of a published snapshot.
func SnapshotName(repository string, sequence int64) string {
	return repository + "." + strconv.FormatInt(sequence, 10) + SnapshotSuffix
}

// SplitSnapshotName recovers the repository ID and sequence from a snapshot
// torrent name, rejecting anything that is not one.
func SplitSnapshotName(name string) (string, int64, error) {
	if !strings.HasSuffix(name, SnapshotSuffix) {
		return "", 0, fmt.Errorf("%w: %q does not end with %q", ErrBadMagnet, name, SnapshotSuffix)
	}
	trimmed := strings.TrimSuffix(name, SnapshotSuffix)
	dot := strings.LastIndexByte(trimmed, '.')
	if dot < 0 {
		return "", 0, fmt.Errorf("%w: %q does not name <repository>.<sequence>%s", ErrBadMagnet, name, SnapshotSuffix)
	}
	repository, sequenceText := trimmed[:dot], trimmed[dot+1:]
	if _, err := identity.ParseRepoID(repository); err != nil {
		return "", 0, fmt.Errorf("%w: %q: %v", ErrBadMagnet, name, err)
	}
	sequence, err := strconv.ParseInt(sequenceText, 10, 64)
	if err != nil || sequence < 1 {
		return "", 0, fmt.Errorf("%w: %q has no positive sequence number", ErrBadMagnet, name)
	}
	return repository, sequence, nil
}
