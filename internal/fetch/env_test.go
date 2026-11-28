// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package fetch_test

import (
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/fetch"
)

// TestTimeoutFromEnv pins the GOT_FETCH_TIMEOUT contract: valid values win,
// invalid or too-short values fall back with a note, and an unset variable
// leaves the caller's default untouched.
func TestTimeoutFromEnv(t *testing.T) {
	t.Setenv("GOT_FETCH_TIMEOUT", "")
	if got := fetch.TimeoutFromEnv(10 * time.Minute); got != 10*time.Minute {
		t.Fatalf("unset variable changed the fallback: %v", got)
	}

	cases := []struct {
		raw  string
		want time.Duration
	}{
		{"90s", 90 * time.Second},
		{"600", 10 * time.Minute},
		{"2h30m", 150 * time.Minute},
		{" 5m ", 5 * time.Minute},
		{"bogus", 10 * time.Minute},
		{"0", 10 * time.Minute},
		{"-5m", 10 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv("GOT_FETCH_TIMEOUT", tc.raw)
			if got := fetch.TimeoutFromEnv(10 * time.Minute); got != tc.want {
				t.Fatalf("GOT_FETCH_TIMEOUT=%q: got %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}
