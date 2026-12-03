// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package trackerlist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/torrentx"
)

func TestDefaultRefreshesMirrorsThenUsesFreshCache(t *testing.T) {
	var primaryCalls, mirrorCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary" {
			primaryCalls.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		mirrorCalls.Add(1)
		_, _ = w.Write([]byte(testHTTPTracker + "\n\n" + testUDPTracker + "\n"))
	}))
	defer server.Close()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	opts := refreshOptions{client: server.Client(), sources: []string{server.URL + "/primary", server.URL + "/mirror"}, now: func() time.Time { return now }}
	selection, err := defaultSelection(context.Background(), root, opts)
	if err != nil {
		t.Fatalf("defaultSelection: %v", err)
	}
	if len(selection.Tiers) != 2 || selection.Source != server.URL+"/mirror" || selection.Warning != nil {
		t.Fatalf("selection = %+v, want mirror without warning", selection)
	}
	if primaryCalls.Load() != 1 || mirrorCalls.Load() != 1 {
		t.Fatalf("calls = %d/%d, want primary failure then mirror", primaryCalls.Load(), mirrorCalls.Load())
	}
	cached, err := defaultSelection(context.Background(), root, opts)
	if err != nil || len(cached.Tiers) != 2 {
		t.Fatalf("fresh cached selection = %+v, %v", cached, err)
	}
	if primaryCalls.Load() != 1 || mirrorCalls.Load() != 1 {
		t.Fatal("fresh cache performed another HTTP refresh")
	}
}

func TestDefaultFallsBackToStaleCacheThenEmbedded(t *testing.T) {
	root := t.TempDir()
	textPath, metadataPath := cachePaths(root)
	old := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := writeCache(textPath, metadataPath, [][]string{{testUDPTracker}}, "test", old); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer server.Close()
	opts := refreshOptions{client: server.Client(), sources: []string{server.URL}, now: func() time.Time { return old.Add(48 * time.Hour) }}
	selection, err := defaultSelection(context.Background(), root, opts)
	if err != nil || selection.Warning == nil || len(selection.Tiers) != 1 || selection.Tiers[0][0] != testUDPTracker {
		t.Fatalf("stale fallback = %+v, %v", selection, err)
	}
	selection, err = defaultSelection(context.Background(), t.TempDir(), opts)
	if err != nil || selection.Warning == nil || len(selection.Tiers) != 20 || selection.Source != "embedded" {
		t.Fatalf("embedded fallback = %+v, %v", selection, err)
	}
}

func TestResolvePrecedenceAndContextDisable(t *testing.T) {
	root := t.TempDir()
	t.Setenv(EnvNoTracker, "1")
	selection, err := Resolve(context.Background(), root)
	if err != nil || len(selection.Tiers) != 0 {
		t.Fatalf("disabled Resolve = %+v, %v", selection, err)
	}
	t.Setenv(EnvNoTracker, "0")
	t.Setenv(torrentx.EnvTrackers, testHTTPTracker+"\n"+testUDPTracker+","+testHTTPTracker)
	selection, err = Resolve(context.Background(), root)
	if err != nil || len(selection.Tiers) != 2 || len(selection.Tiers[1]) != 2 {
		t.Fatalf("environment Resolve = %+v, %v", selection, err)
	}
	t.Setenv(EnvList, "ignored-because-trackers-wins")
	selection, err = Resolve(context.Background(), root)
	if err != nil || len(selection.Tiers) != 2 {
		t.Fatalf("GOT_TRACKERS precedence = %+v, %v", selection, err)
	}
	ctx := WithTiers(context.Background(), nil)
	selection, err = Resolve(ctx, root)
	if err != nil || selection.Tiers != nil || selection.Source != "configured" {
		t.Fatalf("explicit nil context = %+v, %v", selection, err)
	}
}

func TestDefaultRejectsInvalidRefreshedList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not a tracker list</html>"))
	}))
	defer server.Close()
	root := t.TempDir()
	selection, err := defaultSelection(context.Background(), root, refreshOptions{client: server.Client(), sources: []string{server.URL}})
	if err != nil || selection.Source != "embedded" || selection.Warning == nil {
		t.Fatalf("invalid refresh selection = %+v, %v", selection, err)
	}
	textPath, metadataPath := cachePaths(root)
	if _, statErr := os.Stat(textPath); !os.IsNotExist(statErr) {
		t.Fatal("invalid refresh was written to the text cache")
	}
	if _, statErr := os.Stat(metadataPath); !os.IsNotExist(statErr) {
		t.Fatal("invalid refresh was written to the metadata cache")
	}
}
