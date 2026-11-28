// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/snapshot"
)

// cacheFixture builds a magnet cache directory the way a download leaves it: a
// real signed snapshot document plus its metainfo sidecar, named as publishers
// name them. With corrupt set, the document on disk no longer hashes to the
// torrent's pieces. It returns the source pointed at the cache, the cache data
// directory, and the verified document bytes.
func cacheFixture(t *testing.T, corrupt bool) (*magnet.Source, string, []byte) {
	t.Helper()
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("identity.Generate: %v", err)
	}
	repo := key.ID()
	snap := &snapshot.Snapshot{
		Format:       snapshot.Format,
		Repository:   repo,
		Sequence:     3,
		ObjectFormat: "sha1",
		Head:         snapshot.Head{OID: strings.Repeat("a", 40), Ref: "refs/heads/main"},
		Refs:         map[string]string{"refs/heads/main": strings.Repeat("a", 40)},
		Artifacts: []snapshot.Artifact{{
			Kind:     "chunk",
			Role:     "chunk",
			InfoHash: strings.Repeat("b", 40),
			SHA256:   strings.Repeat("c", 64),
			Size:     1024,
		}},
		PublishedAt: "2026-11-28T00:00:00Z",
	}
	if err := snap.Sign(key); err != nil {
		t.Fatalf("Sign: %v", err)
	}
	document, err := snap.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	name := magnet.SnapshotName(repo, 3)
	root := t.TempDir()
	staging, err := artifact.NewDir(filepath.Join(root, "staging"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	sidecar := filepath.Join(root, "ingest", name)
	if err := os.MkdirAll(filepath.Dir(sidecar), 0o700); err != nil {
		t.Fatalf("mkdir ingest: %v", err)
	}
	if err := os.WriteFile(sidecar, document, 0o600); err != nil {
		t.Fatalf("write ingest copy: %v", err)
	}
	desc, err := staging.Ingest(sidecar, name)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	// The source reads from <cacheRoot>/magnets/<info-hash>, which is where a
	// download leaves its bytes.
	dataPath := filepath.Join(root, "magnets", desc.InfoHash)
	if err := os.MkdirAll(dataPath, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	documentPath := filepath.Join(dataPath, name)
	if err := os.WriteFile(documentPath, document, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataPath, name+".torrent"), desc.Metainfo, 0o600); err != nil {
		t.Fatalf("write metainfo: %v", err)
	}
	if corrupt {
		tampered := append([]byte(nil), document...)
		tampered[len(tampered)-2] ^= 0x01
		if err := os.WriteFile(documentPath, tampered, 0o600); err != nil {
			t.Fatalf("corrupt snapshot: %v", err)
		}
	}
	source, err := magnet.NewSource(
		magnet.Link{SnapshotInfoHash: desc.InfoHash, Name: name, Length: desc.Size,
			Peers: []string{"127.0.0.1:1"}}.String(),
		root, time.Minute)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	return source, dataPath, document
}

// testCtx bounds a resolve that must not touch the network.
func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestResolveServesVerifiedCache proves the cache-first path answers with bytes
// that still hash to the torrent's pieces - the same binding the download was
// under - without dialling anybody.
func TestResolveServesVerifiedCache(t *testing.T) {
	source, _, want := cacheFixture(t, false)
	got, err := source.Resolve(testCtx(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !got.Cached {
		t.Fatal("Resolve reported a cache hit as a transfer")
	}
	if string(got.Bytes) != string(want) {
		t.Fatal("the cache answered with bytes other than the verified document")
	}
}

// TestResolveRefusesCorruptedCache is D8: a cache entry whose bytes no longer
// hash to the metainfo's pieces must not be served just because it is local - a
// magnet cache is untrusted state like any other. The honest answer is the
// offline error, whose remedy is to re-resolve from peers.
func TestResolveRefusesCorruptedCache(t *testing.T) {
	source, _, _ := cacheFixture(t, true)
	if _, err := source.Resolve(testCtx(t)); !errors.Is(err, magnet.ErrOffline) {
		t.Fatalf("Resolve over a corrupted cache = %v, want ErrOffline", err)
	}
}

// TestResolveServesCacheWithoutMetainfo pins the older-cache behaviour: an entry
// with no sidecar metainfo cannot be piece-checked here, so the name check
// answers and the signature downstream remains the referee.
func TestResolveServesCacheWithoutMetainfo(t *testing.T) {
	source, dir, want := cacheFixture(t, false)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".torrent") {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				t.Fatalf("remove metainfo: %v", err)
			}
		}
	}
	got, err := source.Resolve(testCtx(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !got.Cached || string(got.Bytes) != string(want) {
		t.Fatal("the older-style cache entry did not answer as the verified document")
	}
}
