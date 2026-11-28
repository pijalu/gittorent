// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/packed"
)

// testPackedLink builds a valid packed link for the wiring tests, so they exercise
// the same parsing a user's pasted link goes through.
func testPackedLink(t *testing.T) string {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	uri, err := packed.Link{
		Public:           key.Public(),
		Sequence:         3,
		SnapshotInfoHash: "c8fd1a5885a5f250f616b6d4ee04b6fca72064b6",
		Peers:            []string{"192.168.0.137:58065"},
	}.String()
	if err != nil {
		t.Fatalf("build packed link: %v", err)
	}
	return uri
}

// TestPositionalLocatorLiftsEveryForm proves a locator pasted as the first
// argument reaches the same slot its flag would: a user copies a link out of a chat
// message and runs `got clone <paste> DIR`, so the paste must not be read as a
// directory name.
func TestPositionalLocatorLiftsEveryForm(t *testing.T) {
	link := testPackedLink(t)
	magnetURI := "magnet:?xt=urn:btih:c8fd1a5885a5f250f616b6d4ee04b6fca72064b6&x.pe=127.0.0.1:6881"
	repoID := identity.RepoIDFromPublic(make([]byte, 32))

	type slots struct {
		Pointer string
		Magnet  string
		Packed  string
		ID      string
		Rest    []string
	}
	filled := func(pointer, magnet, packed, id string, rest ...string) slots {
		return slots{Pointer: pointer, Magnet: magnet, Packed: packed, ID: id, Rest: rest}
	}
	cases := []struct {
		name  string
		first string
		want  slots
	}{
		{name: "packed", first: link, want: filled("", "", link, "", "DIR")},
		{name: "magnet", first: magnetURI, want: filled("", magnetURI, "", "", "DIR")},
		{name: "repository id", first: repoID, want: filled("", "", "", repoID, "DIR")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pointerPath, magnetOut, packedOut, idOut, rest :=
				positionalLocator("", "", "", "", []string{tc.first, "DIR"})
			got := filled(pointerPath, magnetOut, packedOut, idOut, rest...)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("slots = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestPositionalLocatorKeepsFlagsWinning proves an explicit flag is not overridden
// by a leading argument: the flag is what the user typed last, and guessing would
// silently fetch something else.
func TestPositionalLocatorKeepsFlagsWinning(t *testing.T) {
	link := testPackedLink(t)
	_, magnetOut, packedOut, _, rest :=
		positionalLocator("", "magnet:?xt=urn:btih:c8fd1a5885a5f250f616b6d4ee04b6fca72064b6&x.pe=127.0.0.1:6881",
			"", "", []string{link, "DIR"})
	if packedOut != "" {
		t.Fatalf("positional packed link %q was accepted beside --magnet", packedOut)
	}
	if magnetOut == "" {
		t.Fatal("--magnet was cleared by a positional argument")
	}
	if strings.Join(rest, ",") != link+",DIR" {
		t.Fatalf("rest %v, want the positional link kept as a target", rest)
	}
}

// TestLocationForPackedCanonicalises proves a pasted link is re-rendered, so what a
// clone records as its origin is the canonical link and not the whitespace a chat
// client added.
func TestLocationForPackedCanonicalises(t *testing.T) {
	link := testPackedLink(t)
	location, err := locationFor("", "", "  "+link+"  ", "")
	if err != nil {
		t.Fatalf("locationFor: %v", err)
	}
	if location != link {
		t.Fatalf("location %q, want the canonical link %q", location, link)
	}
}

// TestLocationForRejectsBadPackedLinks proves a damaged paste fails with a reason
// instead of being fetched as if it were a path.
func TestLocationForRejectsBadPackedLinks(t *testing.T) {
	link := testPackedLink(t)
	for _, bad := range []string{"gotp1:", "gotp1:!!!!", link[:len(link)-4], "gotp2:" + strings.TrimPrefix(link, "gotp1:")} {
		if _, err := locationFor("", "", bad, ""); err == nil {
			t.Fatalf("locationFor accepted %q", bad)
		} else if !strings.Contains(err.Error(), "packed link") {
			t.Fatalf("error %q does not name the packed link", err)
		}
	}
}

// TestLocationForRefusesTwoLocators proves the one-locator rule now counts the
// packed form too, so a caller cannot get two answers to "where from".
func TestLocationForRefusesTwoLocators(t *testing.T) {
	link := testPackedLink(t)
	_, err := locationFor("/tmp/pointer.json", "", link, "")
	if err == nil {
		t.Fatal("locationFor accepted a pointer file and a packed link")
	}
	if !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("error %q does not explain the one-locator rule", err)
	}
}

// TestPackedSourceKeepsTheShortOrigin proves a clone records the packed link it was
// given rather than the magnet it expands to: the origin URL is what a later
// `got pull` re-resolves and what a user reads when something fails.
func TestPackedSourceKeepsTheShortOrigin(t *testing.T) {
	link := testPackedLink(t)
	source, err := resolverForLocation(link, &dhtFlags{}, 0)
	if err != nil {
		t.Fatalf("resolverForLocation: %v", err)
	}
	named, ok := source.(interface{ String() string })
	if !ok {
		t.Fatalf("%T does not render a location", source)
	}
	if named.String() != link {
		t.Fatalf("source location %q, want %q", named.String(), link)
	}
}
