// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentfile_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/torrentfile"
)

// snapshotName builds a plausible snapshot torrent name for one repository.
func snapshotName(t *testing.T, sequence int64) string {
	t.Helper()
	id, err := identity.RepoIDFromPayload(bytes.Repeat([]byte{7}, identity.IDPayloadSize))
	if err != nil {
		t.Fatal(err)
	}
	return id + "." + itoa(sequence) + magnet.SnapshotSuffix
}

// itoa renders a small positive sequence without pulling strconv into every call.
func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// torrentDocument builds metainfo bytes for one name, payload and node list.
func torrentDocument(t *testing.T, name string, payload []byte, nodes []string) []byte {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "payload")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	info := metainfo.Info{PieceLength: artifact.PieceLength}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatalf("build info: %v", err)
	}
	info.Name = name
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("encode info: %v", err)
	}
	document := metainfo.MetaInfo{InfoBytes: infoBytes}
	for _, node := range nodes {
		document.Nodes = append(document.Nodes, metainfo.Node(node))
	}
	var buf bytes.Buffer
	if err := document.Write(&buf); err != nil {
		t.Fatalf("encode document: %v", err)
	}
	return buf.Bytes()
}

// writeTorrent stores metainfo bytes under a temporary .torrent path.
func writeTorrent(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "publication"+torrentfile.Suffix)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	return path
}

// TestReadKeepsTheNameAndTheHints proves a document got wrote is read back with the
// three facts a transfer needs: which file it is, how big it is, and who might have
// it. Everything else the reader produces is derived from these.
func TestReadKeepsTheNameAndTheHints(t *testing.T) {
	name := snapshotName(t, 4)
	payload := []byte("{\"format\":1}\n")
	path := writeTorrent(t, torrentDocument(t, name, payload, []string{"192.168.0.7:51413"}))

	file, err := torrentfile.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if file.Info.Name != name {
		t.Fatalf("name %q, want %q", file.Info.Name, name)
	}
	if file.Info.Length != int64(len(payload)) {
		t.Fatalf("length %d, want %d", file.Info.Length, len(payload))
	}
	if len(file.Info.InfoHash) != 40 {
		t.Fatalf("info-hash %q is not 40 characters", file.Info.InfoHash)
	}
	if len(file.Peers) != 1 || file.Peers[0] != "192.168.0.7:51413" {
		t.Fatalf("peers %v, want the document's node", file.Peers)
	}
	if len(file.Metainfo) == 0 {
		t.Fatal("Read kept no metainfo bytes")
	}
}

// TestReadSkipsUndialableNodes proves a junk `nodes` entry is not fatal: a torrent
// file may list addresses that name no peer, and refusing the whole document over one
// of them would break a perfectly good hand-over. The valid hints are kept.
func TestReadSkipsUndialableNodes(t *testing.T) {
	name := snapshotName(t, 1)
	path := writeTorrent(t, torrentDocument(t, name, []byte("{}\n"),
		[]string{"not a hostport", "0.0.0.0:6881", "127.0.0.1:70000", "10.0.0.5:6881"}))

	file, err := torrentfile.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(file.Peers) != 1 || file.Peers[0] != "10.0.0.5:6881" {
		t.Fatalf("peers %v, want only the dialable node", file.Peers)
	}
}

// TestReadRejectsDocumentsThatAreNotSnapshots proves the reader refuses a document
// whose name is not a published snapshot, before any transfer is attempted: a
// torrent file names bytes, and got only consumes snapshots.
func TestReadRejectsDocumentsThatAreNotSnapshots(t *testing.T) {
	path := writeTorrent(t, torrentDocument(t, "holiday-photos.tar", []byte("x"), nil))
	if _, err := torrentfile.Read(path); err == nil {
		t.Fatal("Read accepted a torrent that does not name a snapshot")
	} else if !strings.Contains(err.Error(), magnet.SnapshotSuffix) {
		t.Fatalf("error %q does not name the expected suffix", err)
	}
}

// TestReadRejectsHostileDocuments proves damaged or hostile input fails with a
// reason and never allocates: a torrent file arrives from wherever the user got it.
func TestReadRejectsHostileDocuments(t *testing.T) {
	name := snapshotName(t, 1)
	good := torrentDocument(t, name, []byte("{}\n"), nil)
	cases := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "not bencode", data: []byte("this is not a torrent")},
		{name: "truncated", data: good[:len(good)/2]},
		{name: "trailing junk", data: append(append([]byte{}, good...), []byte("garbage")...)},
		{name: "path separator in name", data: torrentDocument(t, "../"+name, []byte("{}\n"), nil)},
		{name: "empty payload", data: torrentDocument(t, name, nil, nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTorrent(t, tc.data)
			if _, err := torrentfile.Read(path); err == nil {
				t.Fatalf("Read accepted %s", tc.name)
			}
		})
	}
}

// TestReadRejectsMissingAndHugeFiles proves the file itself is bounded: a torrent
// document is metadata, so a huge file is refused before it is read.
func TestReadRejectsMissingAndHugeFiles(t *testing.T) {
	if _, err := torrentfile.Read(filepath.Join(t.TempDir(), "missing.torrent")); err == nil {
		t.Fatal("Read accepted a path that does not exist")
	}
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge"+torrentfile.Suffix)
	if err := os.WriteFile(huge, make([]byte, torrentfile.MaxBytes+1), 0o600); err != nil {
		t.Fatalf("write huge torrent: %v", err)
	}
	if _, err := torrentfile.Read(huge); err == nil {
		t.Fatal("Read accepted a torrent larger than the metainfo bound")
	}
	// A directory named like a torrent must not be opened as one.
	if _, err := torrentfile.Read(dir); err == nil {
		t.Fatal("Read accepted a directory")
	}
}

// TestNewSourceUsesTheFilesMetainfo proves the resolver carries the document's own
// metainfo, which is what lets a transfer skip the metadata exchange: the file
// already says which bytes are wanted.
func TestNewSourceUsesTheFilesMetainfo(t *testing.T) {
	name := snapshotName(t, 2)
	path := writeTorrent(t, torrentDocument(t, name, []byte("{}\n"), []string{"192.168.0.7:51413"}))

	source, err := torrentfile.NewSource(path, t.TempDir(), time.Minute)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	if len(source.Metainfo) == 0 {
		t.Fatal("source carries no metainfo, so a transfer would need a metadata exchange")
	}
	if source.Link.Name != name {
		t.Fatalf("source names %q, want %q", source.Link.Name, name)
	}
	if len(source.Peers()) != 1 {
		t.Fatalf("source peers %v, want the document's node", source.Peers())
	}
	if !strings.HasPrefix(source.String(), magnet.Prefix) {
		t.Fatalf("source location %q is not a magnet link", source.String())
	}
}

// TestNewSourceRejectsAnUnusableSetup proves the two ways a caller can get this
// wrong are named: a cache root that is missing, and a file that is not a torrent.
func TestNewSourceRejectsAnUnusableSetup(t *testing.T) {
	path := writeTorrent(t, torrentDocument(t, snapshotName(t, 1), []byte("{}\n"), nil))
	if _, err := torrentfile.NewSource(path, "", time.Minute); err == nil {
		t.Fatal("NewSource accepted an empty cache root")
	}
	junk := writeTorrent(t, []byte("not a torrent"))
	if _, err := torrentfile.NewSource(junk, t.TempDir(), time.Minute); err == nil {
		t.Fatal("NewSource accepted a file that is not a torrent")
	}
}
