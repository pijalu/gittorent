// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
)

// TestE2EChunkBytesBoundsWhatAnUpdateCosts is the acceptance test for the update cost the
// readiness review measured: publishing a commit used to rewrite the repository's single
// chunk, so every consumer re-downloaded everything. With a chunk target, a small history is
// split, and the next publication rebuilds one chunk instead of all of them.
func TestE2EChunkBytesBoundsWhatAnUpdateCosts(t *testing.T) {
	const blob = 300 << 10
	h := newHarness(t)
	// Five 300 KB incompressible commits: small enough to fit one chunk under the old
	// defaults, large enough to be split by the default target.
	for i := 0; i < 5; i++ {
		gittest.Commit(t, h.repoDir, "blob"+strconv.Itoa(i)+".bin", incompressibleSalted(blob, i),
			"commit "+strconv.Itoa(i))
	}
	firstChunks, _ := publishWithChunks(t, h, h.pointer, "")
	if firstChunks < 3 {
		t.Fatalf("a 1.5 MB history planned %d chunk(s), so an update would rewrite all of it",
			firstChunks)
	}
	before := stagedBytes(t, h.repoDir)
	gittest.Commit(t, h.repoDir, "blob5.bin", incompressibleSalted(blob, 5), "commit 5")
	total, fresh := publishWithChunks(t, h, filepath.Join(h.root, "second.json"), "")
	if fresh >= total {
		t.Fatalf("the second publication rebuilt %d of %d chunks, so an update costs the whole repository",
			fresh, total)
	}
	after := stagedBytes(t, h.repoDir)
	added := after - before
	if added <= 0 || added >= before {
		t.Fatalf("the update added %d bytes to a %d-byte publication, so it did not transfer less "+
			"than the whole repository", added, before)
	}
	t.Logf("update cost: %d of %d chunks rebuilt, %d bytes added to a %d-byte publication (%.0f%%)",
		fresh, total, added, before, 100*float64(added)/float64(before))
}

// TestE2EChunkBytesFlagIsHonoured proves --chunk-bytes is the knob an operator turns when the
// default does not suit a repository: a tiny target splits the same history further.
func TestE2EChunkBytesFlagIsHonoured(t *testing.T) {
	const blob = 120 << 10
	h := newHarness(t)
	for i := 0; i < 4; i++ {
		gittest.Commit(t, h.repoDir, "blob"+strconv.Itoa(i)+".bin", incompressibleSalted(blob, i),
			"commit "+strconv.Itoa(i))
	}
	chunks, _ := publishWithChunks(t, h, h.pointer, "64k")
	if chunks < 4 {
		t.Fatalf("--chunk-bytes 64k planned %d chunk(s) for 480 KB, so the flag is not in force", chunks)
	}
}

// publishWithChunks publishes the harness repository through the CLI with an optional
// --chunk-bytes value and returns the chunk count and how many were new.
func publishWithChunks(t *testing.T, h *harness, pointer, chunkBytes string) (total, fresh int) {
	t.Helper()
	args := []string{"publish", "--repo", h.repoDir, "--pointer", pointer}
	if chunkBytes != "" {
		args = append(args, "--chunk-bytes", chunkBytes)
	}
	publisher := startProcess(t, h.gitEnv(), filepath.Join(binaries, "got"), args...)
	if err := publisher.waitForOutput("chunks ", 120*time.Second); err != nil {
		t.Fatalf("publish did not report its chunks: %v\n%s", err, publisher.output())
	}
	// The chunk line is "chunks N (new M, already staged K)"; the seeder keeps running, so
	// read it from the output rather than waiting for the process to finish.
	line := chunkLine(publisher.output())
	total, fresh = parseChunkCounts(t, line)
	publisher.kill()
	return total, fresh
}

// chunkLine finds the chunk summary line in a publisher's output.
func chunkLine(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "chunks ") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// parseChunkCounts reads "chunks N (new M, already staged K)".
func parseChunkCounts(t *testing.T, line string) (total, fresh int) {
	t.Helper()
	fields := strings.Fields(strings.NewReplacer("(", " ", ")", " ", ",", " ").Replace(line))
	// fields: chunks, N, new, M, already, staged, K
	if len(fields) < 4 || fields[0] != "chunks" {
		t.Fatalf("cannot read the chunk line %q", line)
	}
	total, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("chunk count %q: %v", fields[1], err)
	}
	fresh, err = strconv.Atoi(fields[3])
	if err != nil {
		t.Fatalf("new chunk count %q: %v", fields[3], err)
	}
	return total, fresh
}

// stagedBytes sums the chunk packs a repository has staged for publishing, which is what a
// consumer has to download: the byte-level cost of a publication.
func stagedBytes(t *testing.T, repoDir string) int64 {
	t.Helper()
	var total int64
	err := filepath.WalkDir(repoDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".pack") ||
			!strings.Contains(path, string(filepath.Separator)+"got"+string(filepath.Separator)) {
			return nil
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("measure staged chunks: %v", err)
	}
	if total == 0 {
		t.Fatal("no staged chunk packs found, so the measurement is meaningless")
	}
	return total
}
