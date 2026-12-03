// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLayoutNames(t *testing.T) {
	root := t.TempDir()
	l := NewLayout(root)
	if l.Config != filepath.Join(root, "daemon.json") {
		t.Fatalf("Config = %q", l.Config)
	}
	if l.Registry != filepath.Join(root, "registry.json") {
		t.Fatalf("Registry = %q", l.Registry)
	}
	if l.PID != filepath.Join(root, "daemon.pid") {
		t.Fatalf("PID = %q", l.PID)
	}
	if l.RemoteCache != filepath.Join(root, "remote", "cache") {
		t.Fatalf("RemoteCache = %q", l.RemoteCache)
	}
	if l.Log != filepath.Join(root, "daemon.jsonl") {
		t.Fatalf("Log = %q", l.Log)
	}
	if l.Socket == "" {
		t.Fatal("Socket name empty; want platform endpoint")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	root := t.TempDir()
	want := Config{
		Format:       FormatVersion,
		Protocol:     ProtocolVersion,
		Version:      "test",
		Listen:       "local",
		StartedAt:    1759000000,
		PID:          4242,
		DownloadJobs: 4,
		SeedLimit:    16,
		RemoteOn:     false,
	}
	if err := SaveConfig(root, &want); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	if _, err := LoadConfig(t.TempDir()); !errors.Is(err, ErrNoState) {
		t.Fatalf("err = %v, want ErrNoState", err)
	}
}

func TestLoadConfigRejectsUnknownFormat(t *testing.T) {
	root := t.TempDir()
	l := NewLayout(root)
	if err := os.MkdirAll(filepath.Dir(l.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.Config, []byte(`{"format": 999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(root); !errors.Is(err, ErrBadState) {
		t.Fatalf("err = %v, want ErrBadState", err)
	}
}

func TestLoadConfigRejectsGarbage(t *testing.T) {
	root := t.TempDir()
	l := NewLayout(root)
	if err := os.MkdirAll(filepath.Dir(l.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.Config, []byte("not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(root); !errors.Is(err, ErrBadState) {
		t.Fatalf("err = %v, want ErrBadState", err)
	}
}

func TestSaveConfigIsAtomic(t *testing.T) {
	// After SaveConfig the directory must contain no leftover temporary
	// files: a crash during the rename window is the only allowed window, and
	// WriteFileAtomic removes its own temporary on failure.
	root := t.TempDir()
	cfg := Config{Format: FormatVersion, Protocol: ProtocolVersion}
	if err := SaveConfig(root, &cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestPIDFileRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := WritePID(root, 1234); err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	pid, err := ReadPID(root)
	if err != nil {
		t.Fatalf("ReadPID: %v", err)
	}
	if pid != 1234 {
		t.Fatalf("pid = %d, want 1234", pid)
	}
	if err := ClearPID(root); err != nil {
		t.Fatalf("ClearPID: %v", err)
	}
	if _, err := ReadPID(root); !errors.Is(err, ErrNoState) {
		t.Fatalf("err after clear = %v, want ErrNoState", err)
	}
}

func TestPrepareStateCreatesLayout(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "state")
	l, err := PrepareState(root)
	if err != nil {
		t.Fatalf("PrepareState: %v", err)
	}
	for _, dir := range []string{root, filepath.Dir(l.Log), l.RemoteCache} {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			t.Fatalf("directory %s not created (%v)", dir, err)
		}
	}
	// User-only state: the daemon socket and registry live here. Windows has
	// no POSIX modes (see internal/identity), so the check is unix-only.
	fi, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); runtime.GOOS != "windows" && perm&0o077 != 0 {
		t.Fatalf("state root perm = %o, want no group/other access", perm)
	}
}

// TestCheckTrackersMatch covers the second-start rule for trackers (plan/
// tracker.md §5): an absent state matches any request, a matching tracker set
// passes, a disagreeing set is refused with the stop-and-restart remedy, and
// a bare start against a configured daemon refuses exactly like the
// remote-plane rule does.
func TestCheckTrackersMatch(t *testing.T) {
	configured := [][]string{{"http://tracker.example:6969/announce"}, {"udp://backup.example:6969/announce"}}

	// No daemon state on disk: any request matches.
	if err := CheckTrackersMatch(t.TempDir(), configured, false); err != nil {
		t.Fatalf("absent state: %v", err)
	}

	root := writeTrackerState(t, configured, false)
	if err := CheckTrackersMatch(root, configured, false); err != nil {
		t.Fatalf("matching request: %v", err)
	}
	err := CheckTrackersMatch(root, [][]string{{"http://other.example/announce"}}, false)
	if err == nil {
		t.Fatal("a different tracker set was accepted")
	}
	for _, want := range []string{"tracker.example:6969", "other.example", "got daemon stop"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to mention %q", err, want)
		}
	}

	// A bare start against a configured daemon refuses, mirroring the
	// remote-plane rule: nothing silently keeps announcing.
	err = CheckTrackersMatch(root, nil, false)
	if err == nil || !strings.Contains(err.Error(), "no trackers") {
		t.Fatalf("bare start error = %v, want a refusal naming the configured set", err)
	}
}

func TestCheckTrackersMatchDisabledState(t *testing.T) {
	// An empty configured set and an explicit kill-switch are not equivalent:
	// the latter must also suppress announce URLs in old metainfo.
	bare := writeTrackerState(t, nil, false)
	if err := CheckTrackersMatch(bare, nil, false); err != nil {
		t.Fatalf("trackerless match: %v", err)
	}
	if err := CheckTrackersMatch(bare, nil, true); err == nil {
		t.Fatal("--no-tracker matched a running daemon that still honors metainfo trackers")
	}
	disabled := writeTrackerState(t, nil, true)
	if err := CheckTrackersMatch(disabled, nil, true); err != nil {
		t.Fatalf("disabled match: %v", err)
	}
	if err := CheckTrackersMatch(disabled, nil, false); err == nil {
		t.Fatal("configured trackerless start matched a running --no-tracker daemon")
	}
}

func writeTrackerState(t *testing.T, trackers [][]string, disabled bool) string {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		Format:       FormatVersion,
		Protocol:     ProtocolVersion,
		Version:      "test",
		Listen:       "local",
		StartedAt:    1759000000,
		PID:          4242,
		DownloadJobs: 4,
		SeedLimit:    16,
		Trackers:     trackers,
		NoTrackers:   disabled,
	}
	if err := SaveConfig(root, &cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return root
}
