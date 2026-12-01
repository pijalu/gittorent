// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// ingestArtifact writes one real artifact (a pack file plus its metainfo)
// into a directory, the way staging and the chunk cache both do, and returns
// the descriptor.
func ingestArtifact(t *testing.T, dir, name string, size int) artifact.Descriptor {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(t.TempDir(), "src")
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}
	if err := os.WriteFile(srcPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	staging, err := artifact.NewDir(dir)
	if err != nil {
		t.Fatalf("artifact.NewDir(%s): %v", dir, err)
	}
	desc, err := staging.Ingest(srcPath, name)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	// The metainfo is stored beside the payload, the way publisher staging
	// and the chunk cache both do.
	if err := os.WriteFile(desc.Path+".torrent", desc.Metainfo, 0o600); err != nil {
		t.Fatal(err)
	}
	return desc
}

func TestPublisherTorrentsEnumeratesVerifiedData(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	desc := ingestArtifact(t, dataDir, "demo.pack", 4096)

	metainfos, err := PublisherTorrents(gitDir)
	if err != nil {
		t.Fatalf("PublisherTorrents: %v", err)
	}
	if len(metainfos) != 1 {
		t.Fatalf("metainfos = %d, want 1", len(metainfos))
	}
	info, err := artifact.Parse(metainfos[0])
	if err != nil {
		t.Fatalf("parse recovered metainfo: %v", err)
	}
	if info.InfoHash != desc.InfoHash {
		t.Fatalf("info-hash = %s, want %s", info.InfoHash, desc.InfoHash)
	}
}

func TestPublisherTorrentsSkipsIncompleteData(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	dataDir := publish.DataDir(state.PublisherDir(gitDir))
	desc := ingestArtifact(t, dataDir, "demo.pack", 4096)

	// The payload vanished: its metainfo is not a candidate, because seeding
	// what is only a filename would advertise bytes nobody can serve.
	if err := os.Remove(filepath.Join(dataDir, desc.Name)); err != nil {
		t.Fatal(err)
	}
	metainfos, err := PublisherTorrents(gitDir)
	if err != nil {
		t.Fatalf("PublisherTorrents: %v", err)
	}
	if len(metainfos) != 0 {
		t.Fatalf("metainfos = %d, want 0 (payload is gone)", len(metainfos))
	}

	// A metainfo that is not parseable is skipped, not fatal: one corrupt
	// candidate must not stop the rest of a publisher's artifacts.
	if err := os.WriteFile(filepath.Join(dataDir, "garbage.torrent"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	desc2 := ingestArtifact(t, dataDir, "demo2.pack", 2048)
	metainfos, err = PublisherTorrents(gitDir)
	if err != nil {
		t.Fatalf("PublisherTorrents after garbage: %v", err)
	}
	if len(metainfos) != 1 {
		t.Fatalf("metainfos = %d, want 1 (only the valid artifact)", len(metainfos))
	}
	info, err := artifact.Parse(metainfos[0])
	if err != nil || info.InfoHash != desc2.InfoHash {
		t.Fatalf("recovered the wrong artifact: %v %+v", err, info)
	}
}

func TestPublisherTorrentsMissingDirectory(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	// A registered publisher that has not published yet (init-only
	// registration) has no data directory and no torrents: valid, empty.
	metainfos, err := PublisherTorrents(gitDir)
	if err != nil {
		t.Fatalf("PublisherTorrents on unpublished source: %v", err)
	}
	if len(metainfos) != 0 {
		t.Fatalf("metainfos = %d, want 0", len(metainfos))
	}
}

func TestCacheTorrentsEnumeratesChunkCache(t *testing.T) {
	root := t.TempDir()
	cacheRoot := cacheFixture(t, root, "demo")
	chunkDir := fetch.ChunkDir(cacheRoot)
	desc := ingestArtifact(t, chunkDir, "demo.pack", 4096)

	metainfos, err := CacheTorrents(cacheRoot)
	if err != nil {
		t.Fatalf("CacheTorrents: %v", err)
	}
	if len(metainfos) != 1 {
		t.Fatalf("metainfos = %d, want 1", len(metainfos))
	}
	info, err := artifact.Parse(metainfos[0])
	if err != nil {
		t.Fatalf("parse recovered metainfo: %v", err)
	}
	if info.InfoHash != desc.InfoHash {
		t.Fatalf("info-hash = %s, want %s", info.InfoHash, desc.InfoHash)
	}

	// A cached pack whose bytes vanished is not a candidate.
	if err := os.Remove(filepath.Join(chunkDir, desc.Name)); err != nil {
		t.Fatal(err)
	}
	metainfos, err = CacheTorrents(cacheRoot)
	if err != nil {
		t.Fatalf("CacheTorrents after removal: %v", err)
	}
	if len(metainfos) != 0 {
		t.Fatalf("metainfos = %d, want 0 (payload is gone)", len(metainfos))
	}
}
