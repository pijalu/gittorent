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
	// Peers are explicit "host:port" addresses; swarm discovery is disabled.
	Peers []string
	// Timeout bounds the exchange when ctx has no deadline.
	Timeout time.Duration
}

// Metadata performs a BEP-9 metadata exchange with explicit peers and returns
// the validated view and the exact metainfo bytes.
func Metadata(ctx context.Context, spec MetadataSpec) (artifact.Info, []byte, error) {
	hash, peers, err := prepareMetadata(spec)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOr(spec.Timeout))
	defer cancel()
	client, err := torrent.NewClient(LoopbackConfig(spec.DataDir, ""))
	if err != nil {
		return artifact.Info{}, nil, fmt.Errorf("start metadata client: %w", err)
	}
	defer func() { _ = client.Close() }()

	t, err := addInfoHash(client, hash)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	t.AddPeers(peers)
	if err := waitForInfo(ctx, t, spec.InfoHash); err != nil {
		return artifact.Info{}, nil, err
	}
	miBytes, err := encodeMetainfo(t)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Info{}, nil, err
	}
	if info.InfoHash != spec.InfoHash {
		return artifact.Info{}, nil, fmt.Errorf("%w: peer supplied metadata for %s, want %s",
			artifact.ErrUnsafeMetainfo, info.InfoHash, spec.InfoHash)
	}
	return info, miBytes, nil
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
	// Timeout bounds the whole transfer when ctx has no deadline.
	Timeout time.Duration
}

// DownloadByInfoHash fetches a single-file torrent that a caller only knows by
// info-hash. It returns the metainfo bytes, the validated view, and the local
// path. Integrity against the info-hash is guaranteed by the torrent's own piece
// hashes; the caller still verifies whatever digest it holds.
func DownloadByInfoHash(ctx context.Context, spec ByInfoHashSpec) (artifact.Info, []byte, string, error) {
	info, miBytes, err := Metadata(ctx, MetadataSpec(spec))
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	path, err := Download(ctx, DownloadSpec{
		DataDir:  spec.DataDir,
		Metainfo: miBytes,
		Peers:    spec.Peers,
		Timeout:  spec.Timeout,
	})
	if err != nil {
		return artifact.Info{}, nil, "", err
	}
	// Download verified the length against the metainfo; the path is dataDir/<name>.
	_, size, err := fsx.HashFile(path)
	if err != nil {
		return artifact.Info{}, nil, "", fmt.Errorf("hash downloaded %s: %w", info.Name, err)
	}
	if size != info.Length {
		return artifact.Info{}, nil, "", fmt.Errorf("%w: %s is %d bytes, metadata says %d",
			ErrArtifactMismatch, info.Name, size, info.Length)
	}
	return info, miBytes, path, nil
}

// prepareMetadata validates the hash and peer list before any network work.
func prepareMetadata(spec MetadataSpec) (infohash.T, []torrent.PeerInfo, error) {
	hash, err := ParseInfoHash(spec.InfoHash)
	if err != nil {
		return infohash.T{}, nil, err
	}
	if len(spec.Peers) == 0 {
		return infohash.T{}, nil, fmt.Errorf("metadata for %s: no peers supplied", spec.InfoHash)
	}
	peers, err := peerInfos(spec.Peers)
	if err != nil {
		return infohash.T{}, nil, err
	}
	return hash, peers, nil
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

// addInfoHash registers a torrent by info-hash, which is all a magnet link
// carries before BEP-9 supplies the info dict.
func addInfoHash(client *torrent.Client, hash infohash.T) (*torrent.Torrent, error) {
	t, _ := client.AddTorrentOpt(torrent.AddTorrentOpts{InfoHash: hash})
	if t == nil {
		return nil, fmt.Errorf("add torrent %s to client", hash.HexString())
	}
	return t, nil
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
