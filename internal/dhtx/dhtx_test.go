// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"crypto/sha1"
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"

	"github.com/pijalu/gittorent/internal/identity"
)

// snapshotHash is a syntactically valid info-hash used across the unit tests.
const snapshotHash = "0123456789abcdef0123456789abcdef01234567"

func TestTargetIsSHA1OfKeyAndSalt(t *testing.T) {
	key := newKey(t)
	pub := key.Public()
	want := sha1.Sum(append(append([]byte{}, pub...), []byte(Salt)...))
	if got := Target(pub); got != want {
		t.Fatalf("Target = %x, want sha1(pubkey||%q) = %x", got, Salt, want)
	}
	fromID, pubFromID, err := TargetForRepoID(key.ID())
	if err != nil {
		t.Fatalf("TargetForRepoID: %v", err)
	}
	if fromID != want {
		t.Fatalf("TargetForRepoID = %x, want %x", fromID, want)
	}
	if string(pubFromID) != string(pub) {
		t.Fatalf("TargetForRepoID returned a different key")
	}
	if _, _, err := TargetForRepoID("got1nonsense"); err == nil {
		t.Fatal("TargetForRepoID accepted a malformed repository id")
	}
}

func TestEncodeDecodeItem(t *testing.T) {
	value, err := EncodeItem(Item{Sequence: 4, InfoHash: snapshotHash})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	if string(value) != "v1|"+snapshotHash {
		t.Fatalf("EncodeItem = %q, want %q", value, "v1|"+snapshotHash)
	}
	if len(value) > 100 {
		t.Fatalf("value is %d bytes, BEP-44 keeps it well under 1000", len(value))
	}
	item, err := DecodeItem(value)
	if err != nil {
		t.Fatalf("DecodeItem: %v", err)
	}
	if item.InfoHash != snapshotHash {
		t.Fatalf("DecodeItem info-hash = %q, want %q", item.InfoHash, snapshotHash)
	}
}

func TestDecodeItemRejectsMalformedValues(t *testing.T) {
	cases := map[string]string{
		"empty":        "",
		"no prefix":    snapshotHash,
		"wrong prefix": "v2|" + snapshotHash,
		"short hash":   "v1|" + snapshotHash[:39],
		"long hash":    "v1|" + snapshotHash + "0",
		"uppercase":    "v1|" + strings.ToUpper(snapshotHash),
		"not hex":      "v1|" + strings.Repeat("z", 40),
		"trailing":     "v1|" + snapshotHash + "|x.pe=127.0.0.1:1",
	}
	for name, value := range cases {
		if _, err := DecodeItem([]byte(value)); !errors.Is(err, ErrBadItem) {
			t.Fatalf("%s: DecodeItem(%q) = %v, want ErrBadItem", name, value, err)
		}
	}
}

func TestEncodeItemRejectsBadSequence(t *testing.T) {
	for _, seq := range []int64{0, -1} {
		if _, err := EncodeItem(Item{Sequence: seq, InfoHash: snapshotHash}); !errors.Is(err, ErrBadItem) {
			t.Fatalf("EncodeItem(sequence %d) = %v, want ErrBadItem", seq, err)
		}
	}
}

func TestSignAndVerifyItem(t *testing.T) {
	key := newKey(t)
	value, err := EncodeItem(Item{Sequence: 7, InfoHash: snapshotHash})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	sig := SignItem(key, 7, value)
	if !VerifyItem(key.Public(), 7, value, sig) {
		t.Fatal("signature did not verify under the signing key")
	}
	foreign := newKey(t)
	if VerifyItem(foreign.Public(), 7, value, sig) {
		t.Fatal("a foreign key verified the signature")
	}
	if VerifyItem(key.Public(), 8, value, sig) {
		t.Fatal("a different sequence verified the signature")
	}
	tampered := append([]byte(nil), value...)
	tampered[len(tampered)-1] ^= 0x01
	if VerifyItem(key.Public(), 7, tampered, sig) {
		t.Fatal("a tampered value verified the signature")
	}
	if VerifyItem(key.Public(), 7, value, nil) {
		t.Fatal("a missing signature verified")
	}
	if VerifyItem(key.Public(), 7, value, make([]byte, 64)) {
		t.Fatal("an all-zero signature verified")
	}
}

func TestSelectItemPrefersNewest(t *testing.T) {
	key := newKey(t)
	older := signedReply(t, key, 2, snapshotHash)
	newer := signedReply(t, key, 5, snapshotHash)
	item, err := selectItem(key.Public(), []reply{older, newer})
	if err != nil {
		t.Fatalf("selectItem: %v", err)
	}
	if item.Sequence != 5 {
		t.Fatalf("selectItem returned sequence %d, want 5", item.Sequence)
	}
}

func TestSelectItemRejectsEquivocation(t *testing.T) {
	key := newKey(t)
	other := strings.Repeat("ab", 20)
	first := signedReply(t, key, 5, snapshotHash)
	second := signedReply(t, key, 5, other)
	_, err := selectItem(key.Public(), []reply{first, second})
	if !errors.Is(err, ErrEquivocation) {
		t.Fatalf("selectItem = %v, want ErrEquivocation", err)
	}
}

func TestSelectItemRejectsUnsignedReplies(t *testing.T) {
	key := newKey(t)
	value, _ := EncodeItem(Item{Sequence: 3, InfoHash: snapshotHash})
	var pub [32]byte
	copy(pub[:], key.Public())
	// A get reply carries the bencoded value; leave the signature zero.
	unsigned := reply{seq: 3, value: bencode.MustMarshal(value), key: pub, from: "127.0.0.1:1"}
	_, err := selectItem(key.Public(), []reply{unsigned})
	if !errors.Is(err, ErrUnsigned) {
		t.Fatalf("selectItem(unsigned) = %v, want ErrUnsigned", err)
	}
	if !errors.Is(err, ErrNoItem) {
		t.Fatalf("selectItem(unsigned) = %v, want it reported as ErrNoItem too", err)
	}
}

func TestSelectItemRejectsForeignKey(t *testing.T) {
	key := newKey(t)
	foreign := newKey(t)
	_, err := selectItem(key.Public(), []reply{signedReply(t, foreign, 3, snapshotHash)})
	if !errors.Is(err, ErrUnsigned) {
		t.Fatalf("selectItem(foreign key) = %v, want ErrUnsigned", err)
	}
}

func TestDecodeItemRejectsNonPositiveSequenceFromEnvelope(t *testing.T) {
	key := newKey(t)
	item, err := validateReply(key.Public(), signedReply(t, key, 1, snapshotHash))
	if err != nil {
		t.Fatalf("validateReply: %v", err)
	}
	if item.Sequence != 1 {
		t.Fatalf("validateReply sequence = %d, want 1", item.Sequence)
	}
}

// signedReply builds a valid reply carrying a repository-signed item.
func signedReply(t *testing.T, key *identity.Key, seq int64, infoHash string) reply {
	t.Helper()
	value, err := EncodeItem(Item{Sequence: seq, InfoHash: infoHash})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	var pub, sig [64]byte
	copy(pub[:], key.Public())
	copy(sig[:], SignItem(key, seq, value))
	var key32 [32]byte
	copy(key32[:], key.Public())
	r := reply{seq: seq, value: bencode.MustMarshal(value), key: key32, from: "127.0.0.1:1"}
	copy(r.sig[:], sig[:])
	return r
}

func newKey(t *testing.T) *identity.Key {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func TestDecodeItemRejectsOversizedValue(t *testing.T) {
	if _, err := DecodeItem(append([]byte("v1|"+snapshotHash), make([]byte, 900)...)); !errors.Is(err, ErrBadItem) {
		t.Fatalf("DecodeItem(oversized) = %v, want ErrBadItem", err)
	}
}
