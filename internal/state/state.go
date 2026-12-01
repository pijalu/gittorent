// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package state persists the two mutable records got keeps: the publisher
// record inside the source repository's git directory, and the client cache
// record that enforces sequence monotonicity on the receiving side.
//
// Both records are written atomically and bounded in size, because they are
// read back at startup and the cache record is the only thing standing between
// a peer and a rollback.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/pijalu/gittorent/internal/fsx"
)

// Format is the on-disk schema version for both records.
const Format = 1

// MaxStateBytes bounds a state file read from disk.
const MaxStateBytes = 1 << 20

// File names inside a state directory.
const (
	PublisherFile = "state.json"
	ClientFile    = "state.json"
)

var (
	// ErrRollback reports a descriptor older than the highest verified one.
	ErrRollback = errors.New("snapshot rollback")
	// ErrConflict reports two different descriptors claiming one sequence.
	ErrConflict = errors.New("conflicting snapshot for the same sequence")
	// ErrBadState reports an unreadable or unsupported state record.
	ErrBadState = errors.New("invalid state record")
)

// ArtifactRecord remembers one published artifact so a publisher can re-seed
// it after a restart without re-deriving the metainfo.
type ArtifactRecord struct {
	InfoHash string `json:"infoHash"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Role     string `json:"role"`
	Name     string `json:"name"`
	// Torrent is the metainfo path relative to the publisher state directory.
	Torrent string `json:"torrent"`
}

// Publisher is the publisher's record of its most recent publication.
type Publisher struct {
	Format         int    `json:"format"`
	Repository     string `json:"repository"`
	Sequence       int64  `json:"sequence"`
	SnapshotDigest string `json:"snapshotDigest"`
	Snapshot       string `json:"snapshot"`
	// SnapshotName is the file and torrent name of the snapshot document.
	SnapshotName string `json:"snapshotName"`
	// SnapshotInfoHash is the info-hash of the snapshot document's own torrent,
	// which is what a magnet link carries (plan.md §3.2c).
	SnapshotInfoHash string `json:"snapshotInfoHash"`
	// SnapshotTorrent is that torrent's metainfo path relative to the state dir.
	SnapshotTorrent string            `json:"snapshotTorrent"`
	HeadRef         string            `json:"headRef"`
	HeadOID         string            `json:"headOid"`
	Refs            map[string]string `json:"refs"`
	Artifacts       []ArtifactRecord  `json:"artifacts"`
	// PointerPath is where the signed pointer for the newest sequence lives.
	// Empty means the default <git-dir>/got/pointer.json. Every later push
	// rewrites the pointer at this recorded location, so the copy consumers
	// hold advances with each sequence (plan/daemon.md §12.3).
	PointerPath string `json:"pointerPath,omitempty"`
}

// PublisherDir returns the publisher state directory for a git directory.
func PublisherDir(gitDir string) string { return filepath.Join(gitDir, "got") }

// LoadPublisher reads the publisher record from dir. A missing record is
// returned as (nil, nil) so callers can treat a first publish as sequence 1.
func LoadPublisher(dir string) (*Publisher, error) {
	path := filepath.Join(dir, PublisherFile)
	data, err := readBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Publisher
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrBadState, path, err)
	}
	if p.Format != Format {
		return nil, fmt.Errorf("%w: %s has format %d, this build supports %d", ErrBadState, path, p.Format, Format)
	}
	if p.Sequence < 0 {
		return nil, fmt.Errorf("%w: %s has negative sequence %d", ErrBadState, path, p.Sequence)
	}
	return &p, nil
}

// Save writes the publisher record atomically.
func (p *Publisher) Save(dir string) error {
	p.Format = Format
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("encode publisher state: %w", err)
	}
	if err := fsx.WriteFileAtomic(filepath.Join(dir, PublisherFile), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write publisher state: %w", err)
	}
	return nil
}

// PublicationsDir is the state-directory subdirectory holding one archived
// record per superseded publication, named `<sequence>.json`.
const PublicationsDir = "publications"

// ArchivePublisher saves a superseded publisher record by sequence, so a
// restart can re-seed every publication whose staged bytes are still on disk
// instead of only the newest one. A nil record (nothing published yet) is a
// no-op; re-archiving the same sequence overwrites atomically, because a
// publication record is immutable once written.
func ArchivePublisher(dir string, p *Publisher) error {
	if p == nil {
		return nil
	}
	p.Format = Format
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("encode archived publication %d: %w", p.Sequence, err)
	}
	archiveDir := filepath.Join(dir, PublicationsDir)
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		return fmt.Errorf("create publication archive directory: %w", err)
	}
	name := filepath.Join(archiveDir, fmt.Sprintf("%d.json", p.Sequence))
	if err := fsx.WriteFileAtomic(name, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("archive publication %d: %w", p.Sequence, err)
	}
	return nil
}

// LoadArchivedPublishers reads every archived publisher record, ascending by
// sequence. A record that names a different repository is kept — the caller
// knows the key and can warn precisely — but a file that exists yet does not
// parse is skipped and reported as a warning, because one damaged archive
// entry must not stop the others from being re-seeded. A missing archive
// directory is an empty archive, not an error.
func LoadArchivedPublishers(dir string) (records []*Publisher, warnings []string, err error) {
	entries, readErr := os.ReadDir(filepath.Join(dir, PublicationsDir))
	if errors.Is(readErr, os.ErrNotExist) {
		return nil, nil, nil
	}
	if readErr != nil {
		return nil, nil, fmt.Errorf("read publication archive: %w", readErr)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		record, err := loadArchivedRecord(dir, entry.Name())
		if err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Sequence < records[j].Sequence })
	return records, warnings, nil
}

// loadArchivedRecord decodes one archived publication file.
func loadArchivedRecord(dir, name string) (*Publisher, error) {
	path := filepath.Join(dir, PublicationsDir, name)
	data, err := readBounded(path)
	if err != nil {
		return nil, fmt.Errorf("read archived publication %s: %w", name, err)
	}
	var record Publisher
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("decode archived publication %s: %v", name, err)
	}
	if record.Format != Format {
		return nil, fmt.Errorf("%w: archived publication %s has format %d, this build supports %d",
			ErrBadState, name, record.Format, Format)
	}
	if record.Sequence < 0 {
		return nil, fmt.Errorf("%w: archived publication %s has negative sequence %d",
			ErrBadState, name, record.Sequence)
	}
	return &record, nil
}

// Client is the client cache's record of the highest verified snapshot.
type Client struct {
	Format         int    `json:"format"`
	Repository     string `json:"repository"`
	Sequence       int64  `json:"sequence"`
	SnapshotDigest string `json:"snapshotDigest"`
	// Snapshot is the cached snapshot path relative to the client state dir.
	Snapshot string `json:"snapshot"`
	// Mirror is the verified bare mirror served to Git.
	Mirror string `json:"mirror"`
}

// LoadClient reads the client record from dir, returning (nil, nil) when the
// cache is empty.
func LoadClient(dir string) (*Client, error) {
	path := filepath.Join(dir, ClientFile)
	data, err := readBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Client
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrBadState, path, err)
	}
	if c.Format != Format {
		return nil, fmt.Errorf("%w: %s has format %d, this build supports %d", ErrBadState, path, c.Format, Format)
	}
	if c.Sequence < 0 {
		return nil, fmt.Errorf("%w: %s has negative sequence %d", ErrBadState, path, c.Sequence)
	}
	return &c, nil
}

// Save writes the client record atomically.
func (c *Client) Save(dir string) error {
	c.Format = Format
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode client state: %w", err)
	}
	if err := fsx.WriteFileAtomic(filepath.Join(dir, ClientFile), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write client state: %w", err)
	}
	return nil
}

// CheckSequence applies the fetch-side freshness rules: a lower sequence is a
// rollback, and an equal sequence with a different digest is a fork. It returns
// ErrUpToDate when nothing new is being offered.
func (c *Client) CheckSequence(sequence int64, digest string) error {
	if c == nil || c.Sequence == 0 {
		return nil
	}
	switch {
	case sequence < c.Sequence:
		return fmt.Errorf("%w: offered sequence %d is older than verified sequence %d", ErrRollback, sequence, c.Sequence)
	case sequence == c.Sequence && digest != c.SnapshotDigest:
		return fmt.Errorf("%w: sequence %d was verified with digest %s but is now %s",
			ErrConflict, sequence, c.SnapshotDigest, digest)
	}
	return nil
}

// IsUpToDate reports whether the offered sequence has already been verified.
func (c *Client) IsUpToDate(sequence int64, digest string) bool {
	return c != nil && c.Sequence == sequence && c.SnapshotDigest == digest
}

func readBounded(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxStateBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, limit is %d", ErrBadState, path, info.Size(), MaxStateBytes)
	}
	return os.ReadFile(path)
}
