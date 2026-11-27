// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package version

import "testing"

// TestStringFallback pins the devel fallback: a build with no linker stamp and
// no module version (the test binary itself) must report Fallback, never an
// empty string.
func TestStringFallback(t *testing.T) {
	previous := stamped
	t.Cleanup(func() { stamped = previous })
	stamped = ""

	got := String()
	if got == "" {
		t.Fatal("String() returned an empty version")
	}
	if got != Fallback {
		t.Fatalf("String() = %q, want %q for an unstamped source build", got, Fallback)
	}
	if Fallback != "devel" {
		t.Fatalf("Fallback = %q, want %q", Fallback, "devel")
	}
}

// TestStringStamped proves the linker stamp wins over build metadata.
func TestStringStamped(t *testing.T) {
	previous := stamped
	t.Cleanup(func() { stamped = previous })
	stamped = "v9.9.9-test"

	if got := String(); got != "v9.9.9-test" {
		t.Fatalf("String() = %q, want the stamped version %q", got, "v9.9.9-test")
	}
}
