// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package dhtx publishes and resolves got repository snapshots through a
// serverless BitTorrent DHT (BEP-44 mutable items, plan.md §9.3).
//
// The mapping is a pure function of the repository ID: the rendezvous target is
// sha1(discovery pubkey ‖ salt), and the item is signed by the Ed25519 discovery
// key that both ID generations encode. For got2 this key only routes discovery;
// the separate ML-DSA-87 key authenticates the snapshot. The value names the
// snapshot torrent by info-hash, so resolving a name never adds a trust anchor:
// discovery decides what to request, and the snapshot signature decides what is
// accepted (§9.4).
package dhtx

import (
	"crypto/ed25519"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/torrent/bencode"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/state"
)

// Salt separates got's rendezvous point from any other use of the same key. It
// is a constant so the target stays a function of the ID alone (§9.2).
const Salt = "got/v1"

// valuePrefix versions the item value so a future scheme can be rejected
// loudly instead of being misread.
const valuePrefix = "v1|"

// infoHashHexLen is the length of a lowercase hex v1 info-hash.
const infoHashHexLen = 40

// ErrBadItem reports an item whose value is malformed or unsupported.
var ErrBadItem = errors.New("invalid dht item")

// ErrUnsigned reports an item at the rendezvous target whose signature does not
// verify under the Ed25519 discovery key. Nodes accept anything at a target, so
// this check binds routing to the repository ID, not content authentication
// (§9.4).
var ErrUnsigned = errors.New("dht item is not signed by the repository key")

// ErrNoItem reports a rendezvous target with no valid item.
var ErrNoItem = errors.New("no dht item found for repository")

// ErrNoNode reports a DHT with nobody to talk to: no bootstrap node answered, so
// discovery is impossible rather than merely unsuccessful.
var ErrNoNode = errors.New("no dht node reachable")

// ErrRollback reports an item older than the highest sequence this client
// already verified, or a publication that would lower a sequence already stored
// in the DHT (§9.4 freshness). It is the consumer's own rollback sentinel, so a
// caller can treat a stale item and a stale snapshot identically.
var ErrRollback = state.ErrRollback

// ErrEquivocation reports one sequence pointing at two different snapshots. It
// is fatal: accepting either would let a hostile node choose history (§9.5).
// Equivocation is exactly the equal-sequence/different-digest conflict the
// verification layer already defines.
var ErrEquivocation = state.ErrConflict

// Item is the mutable record published at a repository's rendezvous target: the
// newest snapshot's sequence and the info-hash of the torrent carrying it.
type Item struct {
	// Sequence is the published snapshot sequence; it is the DHT sequence number.
	Sequence int64
	// InfoHash is the lowercase hex v1 info-hash of the snapshot torrent.
	InfoHash string
}

// Target returns the rendezvous point for a repository public key.
func Target(pub ed25519.PublicKey) bep44.Target {
	return sha1.Sum(append(append([]byte{}, pub...), []byte(Salt)...))
}

// TargetForRepoID returns the rendezvous point named by a repository ID.
func TargetForRepoID(repoID string) (bep44.Target, ed25519.PublicKey, error) {
	pub, err := identity.ParseRepoID(repoID)
	if err != nil {
		return bep44.Target{}, nil, err
	}
	return Target(pub), pub, nil
}

// EncodeItem renders an item value: "v1|<40 hex info-hash>", ASCII, 44 bytes.
func EncodeItem(it Item) ([]byte, error) {
	if err := ValidateItem(it); err != nil {
		return nil, err
	}
	return []byte(valuePrefix + it.InfoHash), nil
}

// ValidateItem checks an item's fields without encoding them.
func ValidateItem(it Item) error {
	if it.Sequence < 1 {
		return fmt.Errorf("%w: sequence %d must be positive", ErrBadItem, it.Sequence)
	}
	if len(it.InfoHash) != infoHashHexLen {
		return fmt.Errorf("%w: info-hash %q is %d characters, want %d", ErrBadItem, it.InfoHash, len(it.InfoHash), infoHashHexLen)
	}
	if it.InfoHash != strings.ToLower(it.InfoHash) {
		return fmt.Errorf("%w: info-hash %q is not lowercase", ErrBadItem, it.InfoHash)
	}
	if _, err := hex.DecodeString(it.InfoHash); err != nil {
		return fmt.Errorf("%w: info-hash %q is not hexadecimal", ErrBadItem, it.InfoHash)
	}
	return nil
}

// DecodeItem parses an item value. Anything that is not exactly the v1 form is
// rejected, so a hostile node cannot smuggle content or a future format in.
func DecodeItem(value []byte) (Item, error) {
	text := string(value)
	if !strings.HasPrefix(text, valuePrefix) {
		return Item{}, fmt.Errorf("%w: value %q lacks the %q prefix", ErrBadItem, text, valuePrefix)
	}
	it := Item{InfoHash: strings.TrimPrefix(text, valuePrefix)}
	if strings.ContainsAny(it.InfoHash, "| \n\t") {
		return Item{}, fmt.Errorf("%w: value %q has trailing fields", ErrBadItem, text)
	}
	// The sequence lives in the DHT envelope, not in the value, so it is filled
	// in by the caller; only the info-hash is validated here.
	if err := validateInfoHash(it.InfoHash); err != nil {
		return Item{}, err
	}
	return it, nil
}

func validateInfoHash(hash string) error {
	return ValidateItem(Item{Sequence: 1, InfoHash: hash})
}

// signBuffer builds the BEP-44 signing buffer for a mutable item: the salt, the
// sequence, and the *bencoded* value. Signing the bencoded form (length prefix
// included) is what makes the signature bind the exact wire bytes a node stores.
func signBuffer(salt []byte, seq int64, value []byte) []byte {
	var buf []byte
	if len(salt) != 0 {
		buf = append(buf, "4:salt"...)
		buf = append(buf, strconv.Itoa(len(salt))...)
		buf = append(buf, ':')
		buf = append(buf, salt...)
	}
	buf = append(buf, "3:seqi"...)
	buf = strconv.AppendInt(buf, seq, 10)
	buf = append(buf, "e1:v"...)
	return append(buf, bencode.MustMarshal(value)...)
}

// SignItem signs an encoded value for seq with a repository key.
func SignItem(key *identity.Key, seq int64, value []byte) []byte {
	return key.Sign(signBuffer([]byte(Salt), seq, value))
}

// VerifyItem reports whether sig is a valid repository signature over value at
// seq. It is the only binding between an item and a repository ID.
func VerifyItem(pub ed25519.PublicKey, seq int64, value, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, signBuffer([]byte(Salt), seq, value), sig)
}
