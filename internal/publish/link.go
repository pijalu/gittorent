// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/packed"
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
// first, and it carries the signed pointers to everything else. trackers are
// flattened into the link's tr hints, so a consumer with no pointer file can
// still find the swarm the publisher chose.
func magnetLink(snapDesc artifact.Descriptor, peers []string, trackers [][]string) (string, error) {
	link, err := magnet.New(snapDesc.InfoHash, snapDesc.Name, snapDesc.Size, peers, flattenTiers(trackers))
	if err != nil {
		return "", fmt.Errorf("build magnet link: %w", err)
	}
	return link.String(), nil
}

// packedLink builds the short form of the same publication: the repository
// identity, the pinned sequence, the snapshot info-hash and the peers, in about
// 160 characters for got1. It is what a person pastes into a chat message, and it
// expands to the magnet link above, so nothing new has to be verified.
func packedLink(key *identity.Key, sequence int64, snapDesc artifact.Descriptor, peers []string) (string, error) {
	link := packed.Link{
		RepositoryID:     key.ID(),
		Sequence:         sequence,
		SnapshotInfoHash: snapDesc.InfoHash,
		Peers:            peers,
	}
	uri, err := link.String()
	if err != nil {
		return "", fmt.Errorf("build packed link: %w", err)
	}
	return uri, nil
}

// writeTorrent saves the publication's snapshot torrent as a `.torrent` document.
//
// A torrent file is the conventional way to hand someone one immutable transfer,
// and it can travel where a chat message cannot: as an attachment, on a USB stick,
// in a download directory. The info dict is copied byte for byte, so the document's
// info-hash is the one the magnet link and the packed link carry and nothing a
// consumer verifies changes. What is added is the `nodes` list (BEP 5): the
// publisher's dialable addresses, which is what makes the file work for a receiver
// that cannot resolve the repository name.
func writeTorrent(path string, snapDesc artifact.Descriptor, peers []string) (string, error) {
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve torrent path %s: %w", path, err)
	}
	mi, err := metainfo.Load(bytes.NewReader(snapDesc.Metainfo))
	if err != nil {
		return "", fmt.Errorf("read staged snapshot metainfo: %w", err)
	}
	mi.Nodes = make([]metainfo.Node, 0, len(peers))
	for _, peer := range peers {
		mi.Nodes = append(mi.Nodes, metainfo.Node(peer))
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return "", fmt.Errorf("encode torrent file: %w", err)
	}
	if err := fsx.WriteFileAtomic(abs, buf.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("write torrent file: %w", err)
	}
	return abs, nil
}

// writePointer publishes the mutable pointer last, after the artifacts it names
// are staged, hashed, and seeded. It links the metainfo of every chunk; the
// snapshot document travels by magnet, so it is not repeated here. trackers are
// the publisher-chosen announce tiers recorded alongside peers as availability
// hints; empty leaves the pointer trackerless.
func writePointer(path, stateDir string, key *identity.Key, sequence int64, digest string,
	chunks []artifact.Descriptor, peers []string, trackers [][]string,
) error {
	dir := filepath.Dir(path)
	snapshotLocation, err := relativeTo(dir, filepath.Join(stateDir, snapshotRel(sequence)))
	if err != nil {
		return err
	}
	links, err := artifactLinks(dir, chunks)
	if err != nil {
		return err
	}
	p := pointer.Pointer{
		Format:         pointer.Format,
		Repository:     key.ID(),
		Sequence:       sequence,
		Snapshot:       snapshotLocation,
		SnapshotSHA256: digest,
		Artifacts:      links,
		Peers:          peers,
		Trackers:       pointer.TrackerTiers(trackers),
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

// artifactLinks expresses every chunk's metainfo path relative to the pointer.
func artifactLinks(dir string, chunks []artifact.Descriptor) ([]pointer.ArtifactLink, error) {
	links := make([]pointer.ArtifactLink, 0, len(chunks))
	for _, desc := range chunks {
		location, err := relativeTo(dir, desc.Path+".torrent")
		if err != nil {
			return nil, err
		}
		links = append(links, pointer.ArtifactLink{InfoHash: desc.InfoHash, Torrent: location})
	}
	return links, nil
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
