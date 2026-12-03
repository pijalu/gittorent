// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types/infohash"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
)

// ErrMetadataTimeout reports a peer set that never supplied the info dict.
var ErrMetadataTimeout = errors.New("timed out fetching torrent metadata")

// MetadataSpec asks for the info dict of one torrent by info-hash.
type MetadataSpec struct {
	// DataDir is the client data directory; metadata exchange needs one but
	// writes nothing into it.
	DataDir string
	// InfoHash is the v1 info-hash in lowercase hex.
	InfoHash string
	// Peers are explicit "host:port" addresses; swarm discovery is disabled
	// unless Discover is also set.
	Peers []string
	// Discover is polled while the exchange runs, so a locator with no peer
	// hints waits for discovery instead of failing outright (§9.6).
	Discover func(ctx context.Context) ([]string, error)
	// Trackers are announce tiers the locator carried (magnet tr=); they are
	// merged into the exchange torrent so peers can come from the tracker too.
	Trackers   [][]string
	NoTrackers bool
	// Timeout bounds the exchange when ctx has no deadline.
	Timeout time.Duration
}

// Metadata performs a BEP-9 metadata exchange with explicit peers and returns
// the validated view and the exact metainfo bytes.
func Metadata(ctx context.Context, spec MetadataSpec) (artifact.Info, []byte, error) {
	peer, err := OpenPeer(PeerConfig{DataDir: spec.DataDir, NoSeed: true, Trackers: spec.Trackers, NoTrackers: spec.NoTrackers})
	if err != nil {
		return artifact.Info{}, nil, err
	}
	defer func() { _ = peer.Close() }()
	return peer.Metadata(ctx, FetchSpec{
		InfoHash: spec.InfoHash,
		Peers:    spec.Peers,
		Discover: spec.Discover,
		Trackers: spec.Trackers,
		Timeout:  spec.Timeout,
	})
}

// ByInfoHashSpec asks for a whole single-file torrent by info-hash: metadata
// first, then the bytes it describes.
type ByInfoHashSpec struct {
	// DataDir receives the downloaded file.
	DataDir string
	// InfoHash is the v1 info-hash in lowercase hex.
	InfoHash string
	// Peers are explicit "host:port" addresses.
	Peers []string
	// Discover is polled while the transfer runs, so a locator with no peer
	// hints waits for discovery instead of failing outright (§9.6).
	Discover func(ctx context.Context) ([]string, error)
	// Trackers are announce tiers the locator carried (magnet tr=); they are
	// merged into the transfer torrent so peers can come from the tracker too.
	Trackers   [][]string
	NoTrackers bool
	// Timeout bounds the whole transfer when ctx has no deadline.
	Timeout time.Duration
}

// DownloadByInfoHash fetches a single-file torrent that a caller only knows by
// info-hash with a throwaway client. It returns the validated view, the metainfo
// bytes and the local path; integrity against the info-hash is guaranteed by the
// torrent's own piece hashes, and the caller still verifies whatever digest it
// holds.
func DownloadByInfoHash(ctx context.Context, spec ByInfoHashSpec) (artifact.Info, []byte, string, error) {
	peer, err := OpenPeer(PeerConfig{DataDir: spec.DataDir, NoSeed: true, Trackers: spec.Trackers, NoTrackers: spec.NoTrackers})
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	defer func() { _ = peer.Close() }()
	info, miBytes, path, err := peer.FetchByInfoHash(ctx, FetchSpec{
		InfoHash: spec.InfoHash,
		Peers:    spec.Peers,
		Discover: spec.Discover,
		Trackers: spec.Trackers,
		Timeout:  spec.Timeout,
	})
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	if _, size, err := fsx.HashFile(path); err != nil {
		return artifact.Info{}, nil, "", fmt.Errorf("hash downloaded %s: %w", info.Name, err)
	} else if size != info.Length {
		return artifact.Info{}, nil, "", fmt.Errorf("%w: %s is %d bytes, metadata says %d",
			ErrArtifactMismatch, info.Name, size, info.Length)
	}
	return info, miBytes, path, nil
}

// ParseInfoHash validates a lowercase hex v1 info-hash.
func ParseInfoHash(hexHash string) (infohash.T, error) {
	if len(hexHash) != 40 {
		return infohash.T{}, fmt.Errorf("info-hash %q is %d characters, want 40", hexHash, len(hexHash))
	}
	if hexHash != strings.ToLower(hexHash) {
		return infohash.T{}, fmt.Errorf("info-hash %q is not lowercase", hexHash)
	}
	var hash infohash.T
	if err := hash.FromHexString(hexHash); err != nil {
		return infohash.T{}, fmt.Errorf("info-hash %q is not hexadecimal", hexHash)
	}
	if hash.IsZero() {
		return infohash.T{}, fmt.Errorf("info-hash %q is the zero hash", hexHash)
	}
	return hash, nil
}

// encodeMetainfo renders the info bytes a peer advertised as a full metainfo
// document, so callers can validate it with the same strict parser artifacts use.
func encodeMetainfo(t *torrent.Torrent) ([]byte, error) {
	info := t.Info()
	if info == nil {
		return nil, fmt.Errorf("%w: torrent has no info", ErrMetadataTimeout)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		return nil, fmt.Errorf("encode info dict: %w", err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return nil, fmt.Errorf("encode metainfo: %w", err)
	}
	return buf.Bytes(), nil
}
