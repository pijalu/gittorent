// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package chunk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/pijalu/gittorent/internal/gitx"
)

// NamePrefix and NameSuffix bracket a chunk's content address, so a published
// chunk name is a pure function of its bytes.
const (
	NamePrefix = "chunk-"
	NameSuffix = ".pack"
)

// Name returns the file name a chunk with this SHA-256 digest is published under.
// Two repositories that produce the same chunk bytes publish the same torrent,
// because a torrent's info-hash covers its name and its content.
func Name(sha256Hex string) string { return NamePrefix + sha256Hex + NameSuffix }

// Pack is one built chunk: its plan, its bytes on disk, and its content address.
type Pack struct {
	// Objects are the object ids the pack holds, sorted.
	Objects []string
	// Path is where Build wrote the pack bytes.
	Path string
	// Name is the content-addressed file and torrent name.
	Name string
	// SHA256 is the hex digest of the pack bytes.
	SHA256 string
	// Size is the pack length in bytes.
	Size int64
}

// Build packs every planned chunk into scratchDir and returns the resulting
// packs in plan order. Chunks whose bytes coincide collapse onto one pack: the
// name is the content address, so the second rename simply replaces the first
// with identical bytes.
func Build(ctx context.Context, runner *gitx.Runner, repoDir, scratchDir string, chunks []Chunk) ([]Pack, error) {
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, fmt.Errorf("create chunk scratch directory: %w", err)
	}
	packs := make([]Pack, 0, len(chunks))
	seen := make(map[string]struct{}, len(chunks))
	for i, c := range chunks {
		pack, err := buildOne(ctx, runner, repoDir, scratchDir, i, c)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[pack.Name]; dup {
			continue
		}
		seen[pack.Name] = struct{}{}
		packs = append(packs, pack)
	}
	return packs, nil
}

// buildOne writes one chunk pack and derives its content address from the bytes
// Git actually produced.
func buildOne(ctx context.Context, runner *gitx.Runner, repoDir, scratchDir string, index int, c Chunk) (Pack, error) {
	tmp, digest, size, err := writePack(ctx, runner, repoDir, scratchDir, index, c)
	if err != nil {
		return Pack{}, err
	}
	name := Name(digest)
	final := filepath.Join(scratchDir, name)
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return Pack{}, fmt.Errorf("store chunk %s: %w", name, err)
	}
	return Pack{Objects: c.Objects, Path: final, Name: name, SHA256: digest, Size: size}, nil
}

// writePack runs git pack-objects into a temporary file while hashing the stream.
func writePack(ctx context.Context, runner *gitx.Runner, repoDir, scratchDir string, index int, c Chunk) (string, string, int64, error) {
	tmp := filepath.Join(scratchDir, fmt.Sprintf(".building-%d.pack", index))
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", 0, fmt.Errorf("create chunk file: %w", err)
	}
	hasher := sha256.New()
	counter := &countingWriter{}
	if err := runner.PackObjects(ctx, repoDir, io.MultiWriter(file, hasher, counter), c.Objects); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return "", "", 0, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", "", 0, fmt.Errorf("close chunk file: %w", err)
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	return tmp, digest, counter.n, nil
}

// countingWriter reports how many bytes passed through it.
type countingWriter struct{ n int64 }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}
