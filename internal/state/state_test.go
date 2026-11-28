// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package state_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/state"
)

func TestPublisherRoundTrip(t *testing.T) {
	dir := t.TempDir()
	missing, err := state.LoadPublisher(dir)
	if err != nil {
		t.Fatalf("LoadPublisher on empty dir: %v", err)
	}
	if missing != nil {
		t.Fatalf("LoadPublisher on empty dir = %+v, want nil", missing)
	}

	want := &state.Publisher{
		Repository:     "got1abc",
		Sequence:       7,
		SnapshotDigest: strings.Repeat("a", 64),
		Snapshot:       "snapshots/7.json",
		HeadRef:        "refs/heads/main",
		HeadOID:        strings.Repeat("b", 40),
		Refs:           map[string]string{"refs/heads/main": strings.Repeat("b", 40)},
		Artifacts: []state.ArtifactRecord{{
			InfoHash: strings.Repeat("c", 40),
			SHA256:   strings.Repeat("d", 64),
			Size:     1234,
			Role:     "base",
			Name:     "got-7.bundle",
			Torrent:  "staging/7/got-7.bundle.torrent",
		}},
	}
	if err := want.Save(dir); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := state.LoadPublisher(dir)
	if err != nil {
		t.Fatalf("LoadPublisher: %v", err)
	}
	if got.Sequence != want.Sequence || got.SnapshotDigest != want.SnapshotDigest ||
		got.Artifacts[0].InfoHash != want.Artifacts[0].InfoHash {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	if got.Format != state.Format {
		t.Fatalf("stored format = %d, want %d", got.Format, state.Format)
	}
}

func TestPublisherRejectsBadRecords(t *testing.T) {
	cases := map[string]string{
		"malformed":    "{not json",
		"wrong format": `{"format":99,"sequence":1}`,
		"negative":     `{"format":1,"sequence":-1}`,
		"oversized":    `{"format":1,"sequence":1,"refs":{"` + strings.Repeat("x", state.MaxStateBytes) + `":"y"}}`,
	}
	for name, body := range cases {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, state.PublisherFile), []byte(body), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
		if _, err := state.LoadPublisher(dir); err == nil {
			t.Fatalf("LoadPublisher accepted %s record", name)
		} else if !errors.Is(err, state.ErrBadState) {
			t.Fatalf("LoadPublisher(%s) error = %v, want ErrBadState", name, err)
		}
	}
}

func TestClientSequenceRules(t *testing.T) {
	const digest = "d1"
	verified := &state.Client{Repository: "got1abc", Sequence: 5, SnapshotDigest: digest}

	if err := verified.CheckSequence(6, "other"); err != nil {
		t.Fatalf("newer sequence rejected: %v", err)
	}
	if err := verified.CheckSequence(5, digest); err != nil {
		t.Fatalf("equal sequence with equal digest rejected: %v", err)
	}
	if !verified.IsUpToDate(5, digest) {
		t.Fatal("IsUpToDate = false for the verified snapshot")
	}
	if err := verified.CheckSequence(4, "other"); !errors.Is(err, state.ErrRollback) {
		t.Fatalf("older sequence error = %v, want ErrRollback", err)
	}
	if err := verified.CheckSequence(5, "different"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("equal sequence with different digest error = %v, want ErrConflict", err)
	}
	var empty *state.Client
	if err := empty.CheckSequence(1, "x"); err != nil {
		t.Fatalf("empty cache rejected a snapshot: %v", err)
	}
	if empty.IsUpToDate(1, "x") {
		t.Fatal("empty cache reported up to date")
	}
}

func TestClientRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := &state.Client{
		Repository:     "got1abc",
		Sequence:       3,
		SnapshotDigest: strings.Repeat("e", 64),
		Snapshot:       "snapshots/3.json",
		Mirror:         "mirror.git",
	}
	if err := want.Save(dir); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, state.ClientFile))
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("state is not valid JSON: %v", err)
	}
	got, err := state.LoadClient(dir)
	if err != nil {
		t.Fatalf("LoadClient: %v", err)
	}
	if got.Sequence != want.Sequence || got.SnapshotDigest != want.SnapshotDigest {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func archivedRecord(seq int64) *state.Publisher {
	return &state.Publisher{
		Repository:     "got1abc",
		Sequence:       seq,
		SnapshotDigest: strings.Repeat("a", 64),
		Snapshot:       fmt.Sprintf("snapshots/%d.json", seq),
		HeadRef:        "refs/heads/main",
		HeadOID:        strings.Repeat("b", 40),
		Refs:           map[string]string{"refs/heads/main": strings.Repeat("b", 40)},
	}
}

func TestArchiveOnAnEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	records, warnings, err := state.LoadArchivedPublishers(dir)
	if err != nil {
		t.Fatalf("LoadArchivedPublishers on empty dir: %v", err)
	}
	if len(records) != 0 || len(warnings) != 0 {
		t.Fatalf("empty archive = %+v / %v, want none", records, warnings)
	}
	if err := state.ArchivePublisher(dir, nil); err != nil {
		t.Fatalf("ArchivePublisher(nil): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, state.PublicationsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a nil record created the archive directory: %v", err)
	}
}

func TestArchivePublishersRoundTrip(t *testing.T) {
	dir := t.TempDir()
	second := archivedRecord(2)
	first := archivedRecord(1)
	if err := state.ArchivePublisher(dir, second); err != nil {
		t.Fatalf("ArchivePublisher(2): %v", err)
	}
	if err := state.ArchivePublisher(dir, first); err != nil {
		t.Fatalf("ArchivePublisher(1): %v", err)
	}
	// Re-archiving the same sequence overwrites, because a publication is
	// immutable once written.
	if err := state.ArchivePublisher(dir, first); err != nil {
		t.Fatalf("re-archive 1: %v", err)
	}

	got, warnings, err := state.LoadArchivedPublishers(dir)
	if err != nil {
		t.Fatalf("LoadArchivedPublishers: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
	if len(got) != 2 || got[0].Sequence != 1 || got[1].Sequence != 2 {
		t.Fatalf("archive = %v, want ascending sequences 1, 2", sequences(got))
	}
}

func sequences(records []*state.Publisher) []int64 {
	out := make([]int64, len(records))
	for i, r := range records {
		out[i] = r.Sequence
	}
	return out
}

func TestArchiveSkipsDamagedEntries(t *testing.T) {
	dir := t.TempDir()
	for _, seq := range []int64{1, 3} {
		if err := state.ArchivePublisher(dir, archivedRecord(seq)); err != nil {
			t.Fatalf("ArchivePublisher(%d): %v", seq, err)
		}
	}
	archive := filepath.Join(dir, state.PublicationsDir)
	if err := os.WriteFile(filepath.Join(archive, "2.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write damaged record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archive, "notes.txt"), []byte("not a record"), 0o600); err != nil {
		t.Fatalf("write non-record file: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(archive, "4.json"), 0o700); err != nil {
		t.Fatalf("write record directory: %v", err)
	}

	got, warnings, err := state.LoadArchivedPublishers(dir)
	if err != nil {
		t.Fatalf("LoadArchivedPublishers: %v", err)
	}
	if len(got) != 2 || got[0].Sequence != 1 || got[1].Sequence != 3 {
		t.Fatalf("archive = %v, want records 1 and 3", sequences(got))
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "2.json") {
		t.Fatalf("warnings = %v, want exactly one naming 2.json", warnings)
	}
}
