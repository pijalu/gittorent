// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package artifact_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
)

func writeFile(t *testing.T, path string, size int) string {
	t.Helper()
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// stageFixture creates a staging directory plus a source bundle of the given
// size and returns both.
func stageFixture(t *testing.T, size int) (*artifact.Dir, string) {
	t.Helper()
	root := t.TempDir()
	src := writeFile(t, filepath.Join(root, "repo.bundle"), size)
	dir, err := artifact.NewDir(filepath.Join(root, "staging"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	return dir, src
}

func TestIngestProducesParseableMetainfo(t *testing.T) {
	dir, src := stageFixture(t, artifact.PieceLength*2+1234)
	desc, err := dir.Ingest(src, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	assertDescriptorMatchesSource(t, dir, src, desc)
	info, err := artifact.Parse(desc.Metainfo)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if info.Name != desc.Name || info.Length != desc.Size || info.InfoHash != desc.InfoHash {
		t.Fatalf("parsed info = %+v, want name %q length %d infohash %q", info, desc.Name, desc.Size, desc.InfoHash)
	}
}

// assertDescriptorMatchesSource checks the staged descriptor against the file it
// was built from.
func assertDescriptorMatchesSource(t *testing.T, dir *artifact.Dir, src string, desc artifact.Descriptor) {
	t.Helper()
	wantDigest, wantSize, err := fsx.HashFile(src)
	if err != nil {
		t.Fatalf("HashFile source: %v", err)
	}
	if desc.SHA256 != wantDigest || desc.Size != wantSize {
		t.Fatalf("descriptor digest/size = %s/%d, want %s/%d", desc.SHA256, desc.Size, wantDigest, wantSize)
	}
	if desc.Name != "got-1.bundle" {
		t.Fatalf("descriptor name = %q", desc.Name)
	}
	if filepath.Dir(desc.Path) != dir.Path() {
		t.Fatalf("staged path %q is not inside staging dir %q", desc.Path, dir.Path())
	}
	if raw, err := hex.DecodeString(desc.InfoHash); err != nil || len(raw) != 20 {
		t.Fatalf("info-hash %q is not a 20-byte hex string: %v", desc.InfoHash, err)
	}
}

func TestIngestIsDeterministic(t *testing.T) {
	dir, src := stageFixture(t, 8192)
	first, err := dir.Ingest(src, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest first: %v", err)
	}
	second, err := dir.Ingest(src, "got-1-copy.bundle")
	if err != nil {
		t.Fatalf("Ingest second: %v", err)
	}
	if first.SHA256 != second.SHA256 {
		t.Fatalf("second ingest digest = %s, want %s", second.SHA256, first.SHA256)
	}
}

// TestVerifyDataProvesCachedBytes is the cache-side guarantee: the bytes a
// download left behind re-hash to the metainfo's pieces, a flipped byte is
// refused, and so is data of the wrong length.
func TestVerifyDataProvesCachedBytes(t *testing.T) {
	dir, src := stageFixture(t, artifact.PieceLength*2+1234)
	desc, err := dir.Ingest(src, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	data, err := os.ReadFile(desc.Path)
	if err != nil {
		t.Fatalf("read staged data: %v", err)
	}
	if err := artifact.VerifyData(data, desc.Metainfo); err != nil {
		t.Fatalf("VerifyData on the staged bytes: %v", err)
	}

	flipped := append([]byte(nil), data...)
	flipped[0] ^= 0xff
	if err := artifact.VerifyData(flipped, desc.Metainfo); !errors.Is(err, artifact.ErrPieceMismatch) {
		t.Fatalf("VerifyData on corrupted data = %v, want ErrPieceMismatch", err)
	}
	if err := artifact.VerifyData(data[:len(data)-1], desc.Metainfo); !errors.Is(err, artifact.ErrPieceMismatch) {
		t.Fatalf("VerifyData on truncated data = %v, want ErrPieceMismatch", err)
	}
	if err := artifact.VerifyData(data, []byte("not a torrent")); !errors.Is(err, artifact.ErrUnsafeMetainfo) {
		t.Fatalf("VerifyData with junk metainfo = %v, want ErrUnsafeMetainfo", err)
	}
}

func TestIngestRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	target := writeFile(t, filepath.Join(root, "real.bundle"), 4096)
	link := filepath.Join(root, "link.bundle")
	if err := os.Symlink(target, link); err != nil {
		// Windows only grants symlink creation with Developer Mode or an elevated
		// token, so this test cannot run there; it is skipped loudly, never passed.
		t.Skipf("cannot create symlink on this platform: %v", err)
	}
	dir, err := artifact.NewDir(filepath.Join(root, "staging"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	if _, err := dir.Ingest(link, "got-1.bundle"); err == nil {
		t.Fatal("Ingest accepted a symlink source")
	} else if !errors.Is(err, artifact.ErrNotRegularFile) {
		t.Fatalf("Ingest error = %v, want ErrNotRegularFile", err)
	}
	if _, err := os.Stat(filepath.Join(dir.Path(), "got-1.bundle")); err == nil {
		t.Fatal("Ingest left an artifact behind after rejecting a symlink")
	}
}

func TestIngestRejectsUnsafeNames(t *testing.T) {
	root := t.TempDir()
	src := writeFile(t, filepath.Join(root, "repo.bundle"), 1024)
	dir, err := artifact.NewDir(filepath.Join(root, "staging"))
	if err != nil {
		t.Fatalf("NewDir: %v", err)
	}
	for _, name := range []string{"", ".", "..", "../escape.bundle", "sub/dir.bundle", "a\\b", "bad\x00name", "got-1.bundle.part"} {
		if _, err := dir.Ingest(src, name); err == nil {
			t.Fatalf("Ingest accepted unsafe name %q", name)
		}
	}
}

// metainfoBytes builds raw metainfo from an info dictionary so hostile shapes
// can be tested directly.
func metainfoBytes(t *testing.T, info metainfo.Info) []byte {
	t.Helper()
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("bencode info: %v", err)
	}
	var buf bytes.Buffer
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	if err := mi.Write(&buf); err != nil {
		t.Fatalf("write metainfo: %v", err)
	}
	return buf.Bytes()
}

func piecesFor(length, pieceLength int64) []byte {
	n := int((length-1)/pieceLength+1) * 20
	return make([]byte, n)
}

func TestParseRejectsHostileMetainfo(t *testing.T) {
	const pieceLength = 262144
	valid := metainfo.Info{
		Name:        "got-1.bundle",
		Length:      4096,
		PieceLength: pieceLength,
		Pieces:      piecesFor(4096, pieceLength),
	}
	if _, err := artifact.Parse(metainfoBytes(t, valid)); err != nil {
		t.Fatalf("Parse rejected the baseline metainfo: %v", err)
	}

	traversal := valid
	traversal.Name = "../../etc/passwd"
	absolute := valid
	absolute.Name = "/etc/passwd"
	parent := valid
	parent.Name = ".."
	control := valid
	control.Name = "bad\x01name"
	shortPieces := valid
	shortPieces.Length = 4096 + pieceLength
	badPieceLength := valid
	badPieceLength.PieceLength = 1024
	emptyFile := valid
	emptyFile.Length = 0
	multiFile := metainfo.Info{
		Name:        "dir",
		PieceLength: pieceLength,
		Pieces:      piecesFor(4096, pieceLength),
		Files:       []metainfo.FileInfo{{Length: 4096, Path: []string{"got-1.bundle"}}},
	}

	cases := map[string][]byte{
		"traversal":      metainfoBytes(t, traversal),
		"absolute":       metainfoBytes(t, absolute),
		"parent":         metainfoBytes(t, parent),
		"control char":   metainfoBytes(t, control),
		"wrong pieces":   metainfoBytes(t, shortPieces),
		"tiny piece len": metainfoBytes(t, badPieceLength),
		"empty file":     metainfoBytes(t, emptyFile),
		"multi file":     metainfoBytes(t, multiFile),
		"empty":          nil,
		"garbage":        []byte("not bencode at all"),
		"oversized":      make([]byte, artifact.MaxMetainfoBytes+1),
	}
	for name, data := range cases {
		if _, err := artifact.Parse(data); err == nil {
			t.Fatalf("Parse accepted hostile metainfo %q", name)
		} else if !errors.Is(err, artifact.ErrUnsafeMetainfo) {
			t.Fatalf("Parse(%q) error = %v, want ErrUnsafeMetainfo", name, err)
		}
	}
}

func TestParseRejectsV2Hybrid(t *testing.T) {
	const pieceLength = 262144
	infoBytes, err := bencode.Marshal(metainfo.Info{
		Name:        "got-1.bundle",
		Length:      4096,
		PieceLength: pieceLength,
		Pieces:      piecesFor(4096, pieceLength),
	})
	if err != nil {
		t.Fatalf("bencode: %v", err)
	}
	data, err := bencode.Marshal(map[string]any{
		"info":         bencode.Bytes(infoBytes),
		"piece layers": map[string]string{"abc": "def"},
	})
	if err != nil {
		t.Fatalf("bencode metainfo: %v", err)
	}
	if _, err := artifact.Parse(data); err == nil {
		t.Fatal("Parse accepted a v2/hybrid metainfo")
	}
}

// announceOf decodes the announce fields of raw metainfo bytes.
func announceOf(t *testing.T, miBytes []byte) (string, [][]string) {
	t.Helper()
	var mi metainfo.MetaInfo
	if err := bencode.Unmarshal(miBytes, &mi); err != nil {
		t.Fatalf("decode metainfo: %v", err)
	}
	return mi.Announce, mi.AnnounceList
}

// TestIngestWithTrackersNamesAnnounce covers the tracker carrier at the
// artifact layer: trackers land in announce and announce-list, and the
// trackerless default is exactly the old bytes.
func TestIngestWithTrackersNamesAnnounce(t *testing.T) {
	dir, src := stageFixture(t, 8192)
	trackers := []string{
		"http://tracker.example:6969/announce",
		"udp://backup.example:6969/announce",
	}
	desc, err := dir.IngestWithTrackers(src, "got-1.bundle", trackers)
	if err != nil {
		t.Fatalf("IngestWithTrackers: %v", err)
	}
	announce, announceList := announceOf(t, desc.Metainfo)
	if announce != trackers[0] {
		t.Fatalf("announce = %q, want the first tracker", announce)
	}
	if len(announceList) != 1 || strings.Join(announceList[0], "|") != strings.Join(trackers, "|") {
		t.Fatalf("announce-list = %v, want one tier with the trackers", announceList)
	}

	// Gate 1 (plan/tracker.md): trackers live outside the info dict, so the
	// torrent is the same one a trackerless publish of the same name would
	// produce. Same info-hash and digest, different announce.
	plain, err := dir.Ingest(src, "got-1.bundle")
	if err != nil {
		t.Fatalf("plain Ingest: %v", err)
	}
	if plain.InfoHash != desc.InfoHash || plain.SHA256 != desc.SHA256 || plain.Size != desc.Size {
		t.Fatalf("tracked ingest descriptor = %s/%s/%d, want the trackerless one %s/%s/%d",
			desc.InfoHash, desc.SHA256, desc.Size, plain.InfoHash, plain.SHA256, plain.Size)
	}
	if announce, list := announceOf(t, plain.Metainfo); announce != "" || len(list) != 0 {
		t.Fatalf("trackerless ingest named announce %q / %v", announce, list)
	}
}

// TestIngestWithTrackerTiersPreservesBEP12 pins the publisher's tier grammar:
// repeated flags remain separate tiers instead of collapsing into one.
func TestIngestWithTrackerTiersPreservesBEP12(t *testing.T) {
	dir, src := stageFixture(t, 8192)
	tiers := [][]string{{"http://a.example/announce", "udp://b.example:6969/announce"}, {"https://c.example/announce"}}
	desc, err := dir.IngestWithTrackerTiers(src, "got-1.bundle", tiers)
	if err != nil {
		t.Fatalf("IngestWithTrackerTiers: %v", err)
	}
	announce, list := announceOf(t, desc.Metainfo)
	if announce != tiers[0][0] || len(list) != 2 || len(list[0]) != 2 || list[0][1] != tiers[0][1] || list[1][0] != tiers[1][0] {
		t.Fatalf("announce carriers = %q / %v, want %v", announce, list, tiers)
	}
	stripped, err := artifact.ReAnnounceTiers(desc.Metainfo, nil)
	if err != nil {
		t.Fatalf("ReAnnounceTiers strip: %v", err)
	}
	announce, list = announceOf(t, stripped)
	if announce != "" || len(list) != 0 {
		t.Fatalf("--no-tracker left carriers %q / %v", announce, list)
	}
	info, err := artifact.Parse(stripped)
	if err != nil || info.InfoHash != desc.InfoHash {
		t.Fatalf("stripped info = %+v, %v; want hash %s", info, err, desc.InfoHash)
	}
}

// TestReAnnounceKeepsTheTorrent is gate 1 for the rewrite path: upgrading an
// already staged metainfo with trackers preserves the info bytes exactly, and
// a rewrite with the same trackers is stable.
func TestReAnnounceKeepsTheTorrent(t *testing.T) {
	dir, src := stageFixture(t, 8192)
	desc, err := dir.Ingest(src, "got-1.bundle")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	miBytes := desc.Metainfo
	trackers := []string{"http://tracker.example:6969/announce"}
	rewritten, err := artifact.ReAnnounce(miBytes, trackers)
	if err != nil {
		t.Fatalf("ReAnnounce: %v", err)
	}
	var before metainfo.MetaInfo
	if err := bencode.Unmarshal(miBytes, &before); err != nil {
		t.Fatalf("decode before: %v", err)
	}
	assertReAnnouncedCarriers(t, before.InfoBytes, rewritten, trackers)

	// The info-hash the artifact layer reports is unchanged, which is what a
	// cloner keys the cache on.
	info, err := artifact.Parse(rewritten)
	if err != nil {
		t.Fatalf("Parse rewritten: %v", err)
	}
	if info.InfoHash != desc.InfoHash {
		t.Fatalf("rewritten info-hash = %s, want %s", info.InfoHash, desc.InfoHash)
	}

	// Rewriting twice is stable, so a re-publication cannot churn stored
	// metainfos.
	again, err := artifact.ReAnnounce(rewritten, trackers)
	if err != nil {
		t.Fatalf("second ReAnnounce: %v", err)
	}
	if !bytes.Equal(again, rewritten) {
		t.Fatal("second ReAnnounce produced different bytes")
	}

	// Garbage input is refused, never silently served.
	if _, err := artifact.ReAnnounce([]byte("not a metainfo"), trackers); err == nil {
		t.Fatal("ReAnnounce accepted garbage bytes")
	}
}

// assertReAnnouncedCarriers checks one rewritten metainfo against the
// tracker set it was given: announce is the first URL, the announce-list is
// one tier in order, and the info bytes are the ones that came in.
func assertReAnnouncedCarriers(t *testing.T, before, rewritten []byte, trackers []string) {
	t.Helper()
	var after metainfo.MetaInfo
	if err := bencode.Unmarshal(rewritten, &after); err != nil {
		t.Fatalf("decode rewritten: %v", err)
	}
	if !bytes.Equal(before, after.InfoBytes) {
		t.Fatal("ReAnnounce changed the info bytes: the torrent would change identity")
	}
	announce, announceList := announceOf(t, rewritten)
	if announce != trackers[0] {
		t.Fatalf("rewritten announce = %q, want %q", announce, trackers[0])
	}
	if len(announceList) != 1 || announceList[0][0] != trackers[0] {
		t.Fatalf("rewritten announce-list = %v, want one tier with the tracker", announceList)
	}
}
