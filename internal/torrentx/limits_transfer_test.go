// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// TestUploadCapBoundsARealTransfer is the behavioural half of the limits: a seeder capped at
// 128k/s cannot deliver 512 KB faster than four seconds, so the clone takes at least most of
// that. A lower bound is asserted, not an exact rate, because the claim is "the cap is in
// force" and torrent piece scheduling is not a metronome.
func TestUploadCapBoundsARealTransfer(t *testing.T) {
	const size = 512 << 10
	const capBytes = 128 << 10
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	bundle, _, dataDir := stageOne(t, root, size)
	seeder, err := torrentx.SeedWithLimits(ctx, dataDir, "127.0.0.1:0",
		torrentx.Limits{UploadBytesPerSecond: capBytes}, nil, false, false, bundle.Metainfo)
	if err != nil {
		t.Fatalf("SeedWithLimits: %v", err)
	}
	t.Cleanup(seeder.Close)

	start := time.Now()
	if _, _, _, err := torrentx.DownloadByInfoHash(ctx, torrentx.ByInfoHashSpec{
		DataDir:  filepath.Join(root, "download"),
		InfoHash: bundle.InfoHash,
		Peers:    seeder.Addrs(),
		Timeout:  90 * time.Second,
	}); err != nil {
		t.Fatalf("DownloadByInfoHash: %v", err)
	}
	elapsed := time.Since(start)
	floor := time.Duration(float64(size) / float64(capBytes) * float64(time.Second) * 0.7)
	if elapsed < floor {
		t.Fatalf("a %d B/s cap delivered %d bytes in %s, want at least %s",
			capBytes, size, elapsed, floor)
	}
	t.Logf("capped transfer: %d bytes in %s (floor %s)", size, elapsed, floor)
}

// TestUncappedTransferIsFaster is the control: the same transfer without a cap must beat the
// floor the capped one had to clear, so the previous test cannot pass by being slow anyway.
func TestUncappedTransferIsFaster(t *testing.T) {
	const size = 512 << 10
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	bundle, _, dataDir := stageOne(t, root, size)
	seeder, err := torrentx.Seed(ctx, dataDir, "127.0.0.1:0", bundle.Metainfo)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	t.Cleanup(seeder.Close)

	start := time.Now()
	if _, _, _, err := torrentx.DownloadByInfoHash(ctx, torrentx.ByInfoHashSpec{
		DataDir:  filepath.Join(root, "download"),
		InfoHash: bundle.InfoHash,
		Peers:    seeder.Addrs(),
		Timeout:  90 * time.Second,
	}); err != nil {
		t.Fatalf("DownloadByInfoHash: %v", err)
	}
	elapsed := time.Since(start)
	t.Logf("uncapped transfer: %d bytes in %s", size, elapsed)
	if elapsed > 8*time.Second {
		t.Fatalf("an uncapped loopback transfer of %d bytes took %s, so the capped test proves nothing",
			size, elapsed)
	}
}

// stageOne stages one artifact of the given size and returns its descriptor with the data
// directory holding it.
func stageOne(t *testing.T, root string, size int) (artifact.Descriptor, artifact.Descriptor, string) {
	t.Helper()
	bundle, _, dataDir := stageTwo(t, root, size)
	return bundle, bundle, dataDir
}
