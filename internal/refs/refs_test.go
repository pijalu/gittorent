// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package refs

import "testing"

func TestIsPublic(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"refs/heads/main", true},
		{"refs/heads/feature/nested", true},
		{"refs/tags/v1.0.0", true},
		{"refs/notes/commits", false},
		{"refs/pull/1/head", false},
		{"refs/remotes/origin/main", false},
		{"refs/heads/", false},
		{"refs/tags/", false},
		{"refs/heads/..", false},
		{"refs/heads/main..other", false},
		{"refs/heads/main/", false},
		{"refs/heads/with space", false},
		{"refs/heads/-leading-dash", false},
		{"refs/heads/trailing.", false},
		{"heads/main", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := IsPublic(tt.name); got != tt.want {
			t.Errorf("IsPublic(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestValidOID(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"aad5f85cd467a535aa55453beba2480add668f44", true},
		{"AAD5F85CD467A535AA55453BEBA2480ADD668F44", false},
		{"aad5f85cd467a535aa55453beba2480add668f4", false},
		{"aad5f85cd467a535aa55453beba2480add668f44a", false},
		{"zad5f85cd467a535aa55453beba2480add668f44", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := ValidOID(tt.in); got != tt.want {
			t.Errorf("ValidOID(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestValidSHA256(t *testing.T) {
	if !ValidSHA256("0566b8c56ea26c43633a6c441169aaf8f47920f6e52e4ecc0a55c1869dc60cce") {
		t.Fatal("expected valid sha256 digest")
	}
	if ValidSHA256("0566b8c56ea26c43633a6c441169aaf8f47920f6e52e4ecc0a55c1869dc60cc") {
		t.Fatal("expected short digest to be rejected")
	}
}
