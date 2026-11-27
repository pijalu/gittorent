// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/pointer"
)

// pointerPath resolves the pointer location for a publication.
func pointerPath(opts Options, stateDir string) (string, error) {
	if opts.PointerPath == "" {
		return filepath.Join(stateDir, "pointer.json"), nil
	}
	abs, err := filepath.Abs(opts.PointerPath)
	if err != nil {
		return "", fmt.Errorf("resolve pointer path %s: %w", opts.PointerPath, err)
	}
	return abs, nil
}

// magnetLink builds the shareable link for one publication. It names the
// snapshot torrent, not the bundle: the snapshot is what a consumer must verify
// first, and it carries the signed pointers to everything else.
func magnetLink(snapDesc artifact.Descriptor, peers []string) (string, error) {
	link, err := magnet.New(snapDesc.InfoHash, snapDesc.Name, snapDesc.Size, peers)
	if err != nil {
		return "", fmt.Errorf("build magnet link: %w", err)
	}
	return link.String(), nil
}

// writePointer publishes the mutable pointer last, after the artifacts it names
// are staged, hashed, and seeded.
func writePointer(path, stateDir string, key *identity.Key, sequence int64, digest, snapshotRel string,
	desc artifact.Descriptor, peers []string,
) error {
	dir := filepath.Dir(path)
	snapshotLocation, err := relativeTo(dir, filepath.Join(stateDir, snapshotRel))
	if err != nil {
		return err
	}
	torrentLocation, err := relativeTo(dir, desc.Path+".torrent")
	if err != nil {
		return err
	}
	p := pointer.Pointer{
		Format:         pointer.Format,
		Repository:     key.ID(),
		Sequence:       sequence,
		Snapshot:       snapshotLocation,
		SnapshotSHA256: digest,
		Artifacts:      []pointer.ArtifactLink{{InfoHash: desc.InfoHash, Torrent: torrentLocation}},
		Peers:          peers,
	}
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode pointer: %w", err)
	}
	if err := fsx.WriteFileAtomic(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write pointer: %w", err)
	}
	return nil
}

// relativeTo expresses target relative to dir when that stays inside dir, and
// as an absolute path otherwise, so a pointer outside the state tree still
// names its files precisely.
func relativeTo(dir, target string) (string, error) {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return "", fmt.Errorf("compute pointer location for %s: %w", target, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return target, nil
	}
	return rel, nil
}

// sortedRefNames returns ref names in a stable order so bundle bytes (and thus
// info-hashes) are reproducible for identical ref state.
func sortedRefNames(refs map[string]string) []string {
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
