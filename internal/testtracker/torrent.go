// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testtracker

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/anacrolix/torrent/metainfo"
)

// RewriteTorrent writes a copy of the torrent at in with its announce URL replaced.
//
// Only the top-level `announce` key changes: the info dictionary is copied byte for byte,
// because its hash is the torrent's identity and the seeder is serving exactly that
// content. Re-encoding the info dict would produce a different hash and a torrent nobody
// is seeding.
func RewriteTorrent(in, out, announce string) (metainfo.Hash, error) {
	var zero metainfo.Hash
	mi, err := metainfo.LoadFromFile(in)
	if err != nil {
		return zero, fmt.Errorf("testtracker: load %s: %w", in, err)
	}
	mi.Announce = announce
	mi.AnnounceList = nil
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return zero, fmt.Errorf("testtracker: write %s: %w", out, err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		return zero, fmt.Errorf("testtracker: write %s: %w", out, err)
	}
	return mi.HashInfoBytes(), nil
}

// RewriteDir rewrites every torrent in dir into outDir, returning the name of each
// torrent written and the file it describes.
//
// The seeder's torrents are the ones it published: pointing an outside client at a
// torrent this package invented would prove compatibility with this package instead.
func RewriteDir(dir, outDir, announce string) ([]Rewrite, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("testtracker: read %s: %w", dir, err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("testtracker: create %s: %w", outDir, err)
	}
	var out []Rewrite
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".torrent" {
			continue
		}
		src := filepath.Join(dir, entry.Name())
		dst := filepath.Join(outDir, entry.Name())
		hash, err := RewriteTorrent(src, dst, announce)
		if err != nil {
			return nil, err
		}
		name, err := contentName(dst)
		if err != nil {
			return nil, err
		}
		out = append(out, Rewrite{Path: dst, InfoHash: hash, Name: name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("testtracker: no torrents in %s", dir)
	}
	return out, nil
}

// Rewrite is one torrent prepared for an outside client.
type Rewrite struct {
	// Path is the rewritten torrent file.
	Path string
	// InfoHash is the torrent's identity, unchanged by the rewrite.
	InfoHash metainfo.Hash
	// Name is the single file the torrent describes.
	Name string
}

// contentName returns the name of the file a single-file torrent describes.
func contentName(path string) (string, error) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		return "", fmt.Errorf("testtracker: load %s: %w", path, err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return "", fmt.Errorf("testtracker: info %s: %w", path, err)
	}
	if len(info.Files) > 0 {
		return "", fmt.Errorf("testtracker: %s is not a single-file torrent", path)
	}
	return info.Name, nil
}
