// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package trackerlist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testHTTPTracker = "http://tracker.example:6969/announce"
	testUDPTracker  = "udp://backup.example:6969/announce"
)

func TestEmbeddedTrackersBest(t *testing.T) {
	tiers := Embedded()
	if len(tiers) != 20 {
		t.Fatalf("embedded trackers_best has %d tiers, want 20", len(tiers))
	}
	if got := tiers[0][0]; got != "udp://tracker.opentrackr.org:1337/announce" {
		t.Fatalf("first embedded tracker = %q", got)
	}
	for i, tier := range tiers {
		if len(tier) != 1 {
			t.Fatalf("embedded tier %d = %v, want one URL in upstream order", i, tier)
		}
	}
}

func TestParseList(t *testing.T) {
	tiers, err := Parse([]byte("# comment\n\n" + testHTTPTracker + "\n" + testUDPTracker + "," + testHTTPTracker + "\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tiers) != 2 || len(tiers[0]) != 1 || len(tiers[1]) != 1 || tiers[1][0] != testUDPTracker {
		t.Fatalf("Parse tiers = %v, want deduplicated ordered tiers", tiers)
	}
	if _, err := Parse([]byte("not a URL\n")); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("invalid list error = %v, want numbered line", err)
	}
	if _, err := Parse([]byte("# no trackers\n")); err == nil {
		t.Fatal("Parse accepted an empty list")
	}
}

func TestLoadFileAndURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trackers.txt")
	if err := os.WriteFile(path, []byte(testHTTPTracker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, location := range []string{path, testFileURL(path)} {
		tiers, err := Load(context.Background(), location, nil)
		if err != nil || len(tiers) != 1 || tiers[0][0] != testHTTPTracker {
			t.Fatalf("Load(%q) = %v, %v", location, tiers, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/plain" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		_, _ = w.Write([]byte(testUDPTracker + "\n"))
	}))
	defer server.Close()
	tiers, err := Load(context.Background(), server.URL, server.Client())
	if err != nil || len(tiers) != 1 || tiers[0][0] != testUDPTracker {
		t.Fatalf("Load(URL) = %v, %v", tiers, err)
	}
	if _, err := Load(context.Background(), filepath.Join(path, "missing"), nil); err == nil {
		t.Fatal("Load accepted a missing explicit file")
	}
}

func testFileURL(path string) string {
	path = filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestLoadRejectsBadResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			http.Error(w, "no", http.StatusBadGateway)
		case "/html":
			_, _ = w.Write([]byte("<html>not trackers</html>"))
		default:
			_, _ = w.Write([]byte(strings.Repeat("x", MaxBytes+1)))
		}
	}))
	defer server.Close()
	for _, path := range []string{"/status", "/html", "/large"} {
		if _, err := Load(context.Background(), server.URL+path, server.Client()); err == nil {
			t.Fatalf("Load(%s) accepted a bad response", path)
		}
	}
}
