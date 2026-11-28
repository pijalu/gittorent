// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package chunk_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/pijalu/gittorent/internal/chunk"
)

// TestTargetBytesSplitsASmallHistory is the fix for the update cost the readiness review
// measured: with one big chunk, publishing a commit rewrites it and every consumer
// re-downloads the whole repository. A target smaller than the history splits it, so an
// update only touches the chunk it changed.
func TestTargetBytesSplitsASmallHistory(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 5; i++ {
		r.commit(fmt.Sprintf("f%d.bin", i), 300*1024)
	}
	chunks := r.planChunks(filepath.Join(root, "scratch"),
		chunk.Options{TargetBytes: 256 << 10})
	if len(chunks) < 3 {
		t.Fatalf("a five-commit history of 300 KB files planned %d chunk(s) with a 256 KB target, "+
			"so an update would rewrite the whole repository", len(chunks))
	}
}

// TestTargetBytesWinsOverIndividualBounds proves the single knob is authoritative: a caller
// that sets TargetBytes gets boundaries of that size even if it also passed the older bounds.
func TestTargetBytesWinsOverIndividualBounds(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 4; i++ {
		r.commit(fmt.Sprintf("f%d.bin", i), 200*1024)
	}
	withTarget := r.planChunks(filepath.Join(root, "scratch-a"),
		chunk.Options{TargetBytes: 128 << 10, MinBytes: 1 << 30, MaxBytes: 1 << 30, BoundaryRange: 1})
	if len(withTarget) < 3 {
		t.Fatalf("TargetBytes was overridden by MinBytes/MaxBytes: %d chunk(s)", len(withTarget))
	}
}

// TestDefaultTargetSplitsASmallHistory pins the shipped default, because the number a user
// gets without passing anything is what decides their update cost.
func TestDefaultTargetSplitsASmallHistory(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 5; i++ {
		r.commit(fmt.Sprintf("f%d.bin", i), 300*1024)
	}
	if got := r.planChunks(filepath.Join(root, "scratch"), chunk.Options{}); len(got) < 2 {
		t.Fatalf("the default target planned %d chunk(s) for 1.5 MB of history, "+
			"so every publication would re-send all of it", len(got))
	}
}

// TestAnUnchangedHistoryReplansIdentically proves the boundary rule is content-defined, so
// a failed publish followed by a retry produces the same chunks and reuses the staged ones.
func TestAnUnchangedHistoryReplansIdentically(t *testing.T) {
	root := t.TempDir()
	r := newRepo(t, filepath.Join(root, "repo"))
	for i := 0; i < 4; i++ {
		r.commit(fmt.Sprintf("f%d.bin", i), 200*1024)
	}
	opts := chunk.Options{TargetBytes: 256 << 10}
	first := r.planChunks(filepath.Join(root, "scratch-a"), opts)
	second := r.planChunks(filepath.Join(root, "scratch-b"), opts)
	if len(first) != len(second) {
		t.Fatalf("replanning changed the chunk count: %d then %d", len(first), len(second))
	}
	for i := range first {
		if first[i].Name != second[i].Name {
			t.Fatalf("chunk %d is %s on replan, was %s", i, second[i].Name, first[i].Name)
		}
	}
}
