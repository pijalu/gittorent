// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizePathsPrefersResolvedTemporaryRoot(t *testing.T) {
	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	r := terminalRecorder{root: root}
	got := r.normalizePaths(filepath.Join(resolved, "publisher", ".git", "got"))
	if got != "/work/publisher/.git/got" {
		t.Fatalf("normalized path = %q, want one /work prefix (resolved root %q)", got, resolved)
	}
	argv := r.normalizeArgv([]string{"got", "clone", "--pointer", filepath.Join(resolved, "publisher", "pointer.json")})
	if got := argv[3]; got != "/work/publisher/pointer.json" {
		t.Fatalf("normalized argv path = %q, want /work path", got)
	}
}

func TestTerminalComparisonNormalizesJSONEncodedCacheBytes(t *testing.T) {
	input := `{"stdout":"chunks 1 packs 245 bytes\nrepositories 1 total 39796 bytes\n  bytes 39551\n"}`
	got := normalizeTerminalComparison(input)
	for _, want := range []string{"packs <cache-bytes>", "total <cache-bytes>", `\n  bytes <cache-bytes>\n`} {
		if !strings.Contains(got, want) {
			t.Errorf("normalized JSON %q lacks %q", got, want)
		}
	}
}

func TestTerminalComparisonNormalizesBareRevisionVersion(t *testing.T) {
	event := TerminalEvent{
		ID: "publisher-version", Title: "Version", Directory: "publisher",
		Argv: []string{"got", "version"}, Stdout: "got v0.1.2-176-g6766cc7\n",
		Output: "got v0.1.2-176-g6766cc7\n",
	}
	replayed := event
	replayed.Stdout = "got 6766cc7\n"
	replayed.Output = "got 6766cc7\n"
	if terminalFingerprint(event) != terminalFingerprint(replayed) {
		t.Fatal("shallow CI revision was not normalized like a described version")
	}
	replayed.Stdout = "got 6766cc7 unexpected\n"
	replayed.Output = "got 6766cc7 unexpected\n"
	if terminalFingerprint(event) == terminalFingerprint(replayed) {
		t.Fatal("unexpected version output was normalized away")
	}
}

func TestCompareTerminalRecordingsIncludesExpectedFailures(t *testing.T) {
	recording := TerminalRecording{Schema: 1, Name: "test", Events: []TerminalEvent{
		{ID: "clone", Title: "Clone", Directory: "consumer", Argv: []string{"got", "clone", "gotp1:first"}},
		{ID: "push-denied", Title: "Denied", Directory: "consumer", Argv: []string{"git", "push"}, ExitStatus: 128, ExpectedStatus: 128, Output: "read-only\n"},
	}}
	for i := range recording.Events {
		recording.Events[i].Fingerprint = terminalFingerprint(recording.Events[i])
	}
	replayed := recording
	replayed.Events = append([]TerminalEvent(nil), recording.Events...)
	replayed.Events[0].Argv = []string{"got", "clone", "gotp1:second"}
	replayed.Events[0].Fingerprint = terminalFingerprint(replayed.Events[0])
	if err := CompareTerminalRecordings(recording, replayed); err != nil {
		t.Fatalf("equivalent dynamic token changed comparison: %v", err)
	}
	replayed.Events[1].Output = "unexpected success\n"
	replayed.Events[1].Fingerprint = terminalFingerprint(replayed.Events[1])
	if err := CompareTerminalRecordings(recording, replayed); err == nil || !strings.Contains(err.Error(), "push-denied") {
		t.Fatalf("expected-failure output change was not reported: %v", err)
	}
}
