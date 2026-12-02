// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package torrentfile reads the `.torrent` documents got publishes, so a
// publication can be handed over as a file instead of a link.
//
// A torrent file is the conventional BitTorrent way to name one immutable
// transfer: the info-hash of the signed snapshot torrent, the file name — which
// carries the repository ID and the sequence — and, in the `nodes` list got
// writes, the publisher's dialable addresses. It is a hint like every other
// locator: the snapshot signature and the signed digests decide what is accepted,
// and this package never trusts the document further than that.
//
// Reading a file produces a magnet link for the same bytes, because that is what a
// clone records as its origin: the link keeps working when the file is deleted and
// when the clone moves to another machine.
package torrentfile

import (
	"bytes"
	"fmt"
	"os"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/torrentx"
)

const (
	// Suffix marks a torrent document on disk, which is how a locator argument is
	// recognised as one.
	Suffix = ".torrent"
	// MaxBytes bounds a torrent file read from disk: a torrent file is a metadata
	// document, so the metainfo bound applies.
	MaxBytes = artifact.MaxMetainfoBytes
)

// File is a torrent document read from disk and checked against the shape of a
// published snapshot.
type File struct {
	// Path is where the document was read from, for error messages.
	Path string
	// Info is the validated view of its info dict.
	Info artifact.Info
	// Metainfo is the document exactly as read; a transfer registers it verbatim.
	Metainfo []byte
	// Peers are the dialable addresses the document lists under `nodes`.
	Peers []string
}

// Read loads a torrent file and validates it. A document that does not describe a
// got snapshot — wrong name shape, wrong length, more than one file — is refused
// here, before any socket is opened.
func Read(path string) (*File, error) {
	data, err := readBounded(path)
	if err != nil {
		return nil, err
	}
	info, err := artifact.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("torrent %s: %w", path, err)
	}
	if _, _, err := magnet.SplitSnapshotName(info.Name); err != nil {
		return nil, fmt.Errorf("torrent %s: %w", path, err)
	}
	if info.Length > snapshot.MaxSnapshotBytes {
		return nil, fmt.Errorf("%w: torrent %s is %d bytes, limit is %d",
			artifact.ErrUnsafeMetainfo, path, info.Length, snapshot.MaxSnapshotBytes)
	}
	peers, err := nodePeers(data)
	if err != nil {
		return nil, fmt.Errorf("torrent %s: %w", path, err)
	}
	return &File{Path: path, Info: info, Metainfo: data, Peers: peers}, nil
}

// Magnet renders the link that names the same publication: the info-hash and name
// the document carries, plus the hints it lists.
func (f *File) Magnet() (string, error) {
	// The document's own announce list becomes the link's tr hints: a torrent
	// file built with trackers renders a link that finds the same swarm
	// without reading the file again.
	link, err := magnet.New(f.Info.InfoHash, f.Info.Name, f.Info.Length, f.Peers, f.Trackers())
	if err != nil {
		return "", err
	}
	return link.String(), nil
}

// readBounded reads a torrent file within the metadata bound. The size is checked
// before the read so a huge or special file is refused without allocating it.
func readBounded(path string) ([]byte, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read torrent %s: %w", path, err)
	}
	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("read torrent %s: %w", path, artifact.ErrNotRegularFile)
	}
	if stat.Size() > MaxBytes {
		return nil, fmt.Errorf("%w: torrent file is %d bytes, limit is %d",
			artifact.ErrUnsafeMetainfo, stat.Size(), MaxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read torrent %s: %w", path, err)
	}
	return data, nil
}

// nodePeers returns the addresses a document lists under `nodes` (BEP 5), which is
// where got puts the publisher's addresses. An entry that cannot be dialled is
// skipped rather than fatal: a hint is a hint, and the bytes it leads to are still
// verified against the info-hash, the snapshot signature and the signed digests.
func nodePeers(data []byte) ([]string, error) {
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: decode metainfo: %v", artifact.ErrUnsafeMetainfo, err)
	}
	peers := make([]string, 0, len(mi.Nodes))
	for _, node := range mi.Nodes {
		addr, err := torrentx.PeerAddr(string(node))
		if err != nil {
			continue
		}
		peers = append(peers, addr)
		if len(peers) == magnet.MaxPeers {
			break
		}
	}
	return peers, nil
}

// Trackers returns the announce URLs the document carries (announce plus its
// announce-list tiers, flattened in document order). A URL that is not a
// tracker this build would act on is skipped rather than fatal: the document is
// a hint, and an unusable hint is no hint.
func (f *File) Trackers() []string {
	mi, err := metainfo.Load(bytes.NewReader(f.Metainfo))
	if err != nil {
		return nil
	}
	var raw []string
	for _, tier := range mi.UpvertedAnnounceList() {
		raw = append(raw, tier...)
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, url := range raw {
		validated, err := torrentx.ValidateTrackerURL(url)
		if err != nil || seen[validated] {
			continue
		}
		seen[validated] = true
		out = append(out, validated)
		if len(out) == magnet.MaxTrackers {
			break
		}
	}
	return out
}

// Source fetches the publication a torrent file names. It runs the magnet path —
// same peer hints, same cache, same verification — with the file's own metainfo, so
// the info dict does not have to be exchanged with a peer first.
type Source struct {
	*magnet.Source
	file *File
}

// NewSource reads a torrent file and prepares the resolver that fetches it.
func NewSource(path, cacheRoot string, timeout time.Duration) (*Source, error) {
	file, err := Read(path)
	if err != nil {
		return nil, err
	}
	if cacheRoot == "" {
		return nil, fmt.Errorf("torrent %s: no cache root configured", path)
	}
	uri, err := file.Magnet()
	if err != nil {
		return nil, err
	}
	inner, err := magnet.NewSource(uri, cacheRoot, timeout)
	if err != nil {
		return nil, err
	}
	inner.Metainfo = file.Metainfo
	return &Source{Source: inner, file: file}, nil
}

// String renders the magnet link, which is what a clone records as its origin: the
// document's path would stop working on the next machine, and the link carries
// everything the transfer needs.
func (s *Source) String() string { return s.Source.String() }

// Peers reports the hints the document carries, for a caller that has to print who
// it is about to ask.
func (s *Source) Peers() []string { return append([]string(nil), s.file.Peers...) }
