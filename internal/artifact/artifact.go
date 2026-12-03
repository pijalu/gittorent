// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package artifact turns a verified Git bundle into an immutable torrent
// artifact: a single regular file in a staging directory plus the exact v1
// metainfo bytes that describe it. Parsing is deliberately strict because
// metainfo arrives from untrusted peers.
package artifact

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/fsx"
)

// PieceLength is the fixed piece size for published artifacts. A fixed value
// keeps artifact bytes reproducible across publishers.
const PieceLength = 256 * 1024

// Bounds applied to attacker-controlled values before any allocation.
const (
	// MaxArtifactBytes caps a single published bundle.
	MaxArtifactBytes = 4 << 30
	// MaxMetainfoBytes caps a descriptor downloaded from a peer.
	MaxMetainfoBytes = 1 << 20
	// MinPieceLength and MaxPieceLength bound the declared piece size.
	MinPieceLength = 16 * 1024
	MaxPieceLength = 4 * 1024 * 1024
	// MaxNameLength mirrors the usual filesystem limit.
	MaxNameLength = 200
)

var (
	// ErrUnsafeMetainfo reports metainfo this build refuses to act on.
	ErrUnsafeMetainfo = errors.New("unsafe metainfo")
	// ErrNotRegularFile reports a path that is not a plain file.
	ErrNotRegularFile = errors.New("not a regular file")
	// ErrPieceMismatch reports data that does not hash to the piece hashes its
	// torrent declares.
	ErrPieceMismatch = errors.New("data does not match the torrent's piece hashes")
)

// Descriptor is a staged artifact and the metainfo that publishes it.
type Descriptor struct {
	// Name is the torrent name, which is also the file name in the staging
	// directory that acts as the seeding data directory.
	Name string
	// Path is the absolute path of the staged file.
	Path string
	// SHA256 is the hex digest of the staged bytes.
	SHA256 string
	// Size is the staged file length in bytes.
	Size int64
	// InfoHash is the v1 info-hash of Metainfo, in lowercase hex.
	InfoHash string
	// Metainfo is the exact bencoded torrent file.
	Metainfo []byte
}

// Dir is a staging directory. Every artifact written by got lives here so the
// directory can be handed to the torrent client as its data directory.
type Dir struct {
	path string
}

// NewDir creates (or reuses) a staging directory with owner-only permissions.
func NewDir(path string) (*Dir, error) {
	if path == "" {
		return nil, fmt.Errorf("staging directory path is empty")
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, fmt.Errorf("create staging directory %s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve staging directory %s: %w", path, err)
	}
	return &Dir{path: abs}, nil
}

// Path returns the absolute staging directory path.
func (d *Dir) Path() string { return d.path }

// Ingest copies bundlePath into the staging directory under name, hashes the
// copied bytes, and builds the publishing metainfo from the copy.
//
// The copy is deliberate: it rejects non-regular sources (symlinks, devices,
// FIFOs), and guarantees the hashed bytes and the seeded bytes are the same
// file the torrent describes.
func (d *Dir) Ingest(bundlePath, name string) (Descriptor, error) {
	return d.IngestWithTrackerTiers(bundlePath, name, nil)
}

// IngestWithTrackers is Ingest with an announce tier (BEP 12) embedded in the
// metainfo. The URLs are top-level metainfo keys, so the info dict — and with
// it every info-hash, chunk name and signed digest — is byte-identical to a
// trackerless ingest of the same bytes.
func (d *Dir) IngestWithTrackers(bundlePath, name string, trackers []string) (Descriptor, error) {
	var tiers [][]string
	if len(trackers) > 0 {
		tiers = [][]string{trackers}
	}
	return d.IngestWithTrackerTiers(bundlePath, name, tiers)
}

// IngestWithTrackerTiers is Ingest with BEP-12 announce tiers embedded in the
// metainfo. Tier boundaries and URL order are preserved; only the info dict is
// hashed, so announce changes never change the swarm's info-hash.
func (d *Dir) IngestWithTrackerTiers(bundlePath, name string, trackers [][]string) (Descriptor, error) {
	if err := ValidateName(name); err != nil {
		return Descriptor{}, err
	}
	if strings.HasSuffix(name, ".part") {
		return Descriptor{}, fmt.Errorf("%w: name %q collides with partial-download suffix", ErrUnsafeMetainfo, name)
	}
	if err := requireRegularFile(bundlePath); err != nil {
		return Descriptor{}, err
	}
	dst := filepath.Join(d.path, name)
	if err := fsx.CopyFile(bundlePath, dst, 0o600); err != nil {
		return Descriptor{}, fmt.Errorf("stage bundle %s: %w", bundlePath, err)
	}
	digest, size, err := fsx.HashFile(dst)
	if err != nil {
		return Descriptor{}, fmt.Errorf("hash staged artifact: %w", err)
	}
	if size == 0 {
		return Descriptor{}, fmt.Errorf("%w: staged artifact %s is empty", ErrUnsafeMetainfo, name)
	}
	if size > MaxArtifactBytes {
		return Descriptor{}, fmt.Errorf("%w: artifact %s is %d bytes, limit is %d", ErrUnsafeMetainfo, name, size, MaxArtifactBytes)
	}
	miBytes, infoHash, err := buildMetainfo(dst, trackers)
	if err != nil {
		return Descriptor{}, err
	}
	return Descriptor{
		Name:     name,
		Path:     dst,
		SHA256:   digest,
		Size:     size,
		InfoHash: infoHash,
		Metainfo: miBytes,
	}, nil
}

// requireRegularFile rejects symlinks, devices, FIFOs, and directories before
// any bytes are read from a publisher-supplied path.
func requireRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat bundle %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s has mode %s", ErrNotRegularFile, path, info.Mode())
	}
	return nil
}

// buildMetainfo describes one regular file as a single-file v1 torrent. The
// trackers, when given, become the metainfo's announce (first URL) and
// announce-list (BEP-12 tiers); they are availability hints outside the info dict,
// so they never change what the torrent describes.
func buildMetainfo(path string, trackers [][]string) ([]byte, string, error) {
	info := metainfo.Info{PieceLength: PieceLength}
	if err := info.BuildFromFilePath(path); err != nil {
		return nil, "", fmt.Errorf("build torrent info for %s: %w", path, err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		return nil, "", fmt.Errorf("encode torrent info: %w", err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	if len(trackers) > 0 && len(trackers[0]) > 0 {
		mi.Announce = trackers[0][0]
		mi.AnnounceList = trackers
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return nil, "", fmt.Errorf("encode metainfo: %w", err)
	}
	if buf.Len() > MaxMetainfoBytes {
		return nil, "", fmt.Errorf("%w: metainfo is %d bytes, limit is %d", ErrUnsafeMetainfo, buf.Len(), MaxMetainfoBytes)
	}
	return buf.Bytes(), mi.HashInfoBytes().HexString(), nil
}

// ReAnnounce rewrites a metainfo document's announce keys (announce, one
// announce-list tier) to trackers. The info dict is preserved byte-for-byte, so
// the info-hash of the returned document equals the input's; with no trackers
// the input is returned unchanged. It exists so a re-publication can upgrade
// already staged torrents whose stored metainfo predates the tracker list.
func ReAnnounce(miBytes []byte, trackers []string) ([]byte, error) {
	if len(trackers) == 0 {
		return miBytes, nil
	}
	return ReAnnounceTiers(miBytes, [][]string{trackers})
}

// ReAnnounceTiers rewrites announce and announce-list without touching the
// info bytes. Unlike the compatibility wrapper above, an empty tier set strips
// old carriers: that is how --no-tracker upgrades already staged metainfo.
func ReAnnounceTiers(miBytes []byte, trackers [][]string) ([]byte, error) {
	var mi metainfo.MetaInfo
	if err := bencode.Unmarshal(miBytes, &mi); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafeMetainfo, err)
	}
	mi.Announce = ""
	mi.AnnounceList = nil
	if len(trackers) > 0 && len(trackers[0]) > 0 {
		mi.Announce = trackers[0][0]
		mi.AnnounceList = trackers
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		return nil, fmt.Errorf("re-encode metainfo: %w", err)
	}
	if buf.Len() > MaxMetainfoBytes {
		return nil, fmt.Errorf("%w: metainfo is %d bytes, limit is %d", ErrUnsafeMetainfo, buf.Len(), MaxMetainfoBytes)
	}
	return buf.Bytes(), nil
}

// ValidateName rejects torrent names that could escape the data directory.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty name", ErrUnsafeMetainfo)
	}
	if len(name) > MaxNameLength {
		return fmt.Errorf("%w: name is %d bytes, limit is %d", ErrUnsafeMetainfo, len(name), MaxNameLength)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: name %q is a directory reference", ErrUnsafeMetainfo, name)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: name %q contains a path separator or NUL", ErrUnsafeMetainfo, name)
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: name %q contains a control character", ErrUnsafeMetainfo, name)
		}
	}
	return nil
}

// Info is the validated view of a metainfo file.
type Info struct {
	Name     string
	Length   int64
	InfoHash string
}

// Parse strictly validates untrusted metainfo bytes and returns a printable
// view of them. Only single-file, v1 torrents within the published bounds are
// accepted.
func Parse(data []byte) (Info, error) {
	mi, err := loadMetainfo(data)
	if err != nil {
		return Info{}, err
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return Info{}, fmt.Errorf("%w: decode torrent info: %v", ErrUnsafeMetainfo, err)
	}
	if err := validateSingleFileInfo(info); err != nil {
		return Info{}, err
	}
	return Info{Name: info.Name, Length: info.Length, InfoHash: mi.HashInfoBytes().HexString()}, nil
}

// loadMetainfo bounds and decodes the outer metainfo dictionary, rejecting
// torrents whose shape this build does not support.
func loadMetainfo(data []byte) (*metainfo.MetaInfo, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: metainfo is empty", ErrUnsafeMetainfo)
	}
	if len(data) > MaxMetainfoBytes {
		return nil, fmt.Errorf("%w: metainfo is %d bytes, limit is %d", ErrUnsafeMetainfo, len(data), MaxMetainfoBytes)
	}
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: decode metainfo: %v", ErrUnsafeMetainfo, err)
	}
	if len(mi.PieceLayers) > 0 {
		return nil, fmt.Errorf("%w: hybrid or v2 torrents are not supported", ErrUnsafeMetainfo)
	}
	return mi, nil
}

// validateSingleFileInfo enforces the single-file v1 invariants: a safe name, a
// sane length, an allowed piece length, and a matching piece-count.
func validateSingleFileInfo(info metainfo.Info) error {
	if len(info.Files) > 0 {
		return fmt.Errorf("%w: %d-file torrents are not supported", ErrUnsafeMetainfo, len(info.Files))
	}
	if err := ValidateName(info.Name); err != nil {
		return err
	}
	if info.Length <= 0 || info.Length > MaxArtifactBytes {
		return fmt.Errorf("%w: length %d is outside 1..%d", ErrUnsafeMetainfo, info.Length, MaxArtifactBytes)
	}
	if err := validatePieceLength(info); err != nil {
		return err
	}
	pieces := int((info.Length-1)/info.PieceLength+1) * 20
	if len(info.Pieces) != pieces {
		return fmt.Errorf("%w: %d piece bytes, expected %d for %d bytes in %d-byte pieces",
			ErrUnsafeMetainfo, len(info.Pieces), pieces, info.Length, info.PieceLength)
	}
	return nil
}

func validatePieceLength(info metainfo.Info) error {
	if info.PieceLength < MinPieceLength || info.PieceLength > MaxPieceLength {
		return fmt.Errorf("%w: piece length %d is outside %d..%d", ErrUnsafeMetainfo, info.PieceLength, MinPieceLength, MaxPieceLength)
	}
	return nil
}

// VerifyData proves a file is exactly the data its torrent describes: the same
// strict shape checks as Parse, then every piece re-hashed and compared against
// the metainfo's piece hashes. It is how a cache answers for bytes after the
// download that produced them is over: the client that wrote them was bound by
// these hashes, and this re-checks the binding without a peer.
func VerifyData(data []byte, miBytes []byte) error {
	mi, err := loadMetainfo(miBytes)
	if err != nil {
		return err
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return fmt.Errorf("%w: decode torrent info: %v", ErrUnsafeMetainfo, err)
	}
	if err := validateSingleFileInfo(info); err != nil {
		return err
	}
	if int64(len(data)) != info.Length {
		return fmt.Errorf("%w: data is %d bytes, torrent says %d", ErrPieceMismatch, len(data), info.Length)
	}
	span := int64(info.PieceLength)
	for i := int64(0); i*span < info.Length; i++ {
		start := i * span
		end := min(start+span, info.Length)
		sum := sha1.Sum(data[start:end])
		if !bytes.Equal(sum[:], info.Pieces[i*sha1.Size:(i+1)*sha1.Size]) {
			return fmt.Errorf("%w: piece %d of %s hashes elsewhere", ErrPieceMismatch, i, info.Name)
		}
	}
	return nil
}
