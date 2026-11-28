// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/gittest"
)

// The parity suite: one crafted object at a time, two engines, one verdict
// each. `git fsck --strict` is the definition of a broken object; the
// built-in engine must agree with it on every case. Refusing what git
// accepts would block publications git would take; accepting what git
// refuses would let a client without git verify a pack git would reject.
const (
	testWhen = "1700000000"
	testTZ   = "+0000"
)

// craftedEntry is one raw tree entry in the strict-parity tables: the mode
// spelled exactly as it appears in the object bytes, the name, and the oid
// the entry names ("@blob"/"@dir" resolve to objects craftStrictRepo wrote).
type craftedEntry struct {
	mode string
	name string
	oid  string
}

// TestFsckStrictParityWithGit crafts each hostile (or merely unusual) object
// as a loose object inside an otherwise valid repository and asks both
// engines for a verdict on the same bytes.
func TestFsckStrictParityWithGit(t *testing.T) {
	skipWithoutCanonicalGit(t)
	ctx := context.Background()

	cases := []struct {
		name     string
		entries  []craftedEntry
		commit   func(treeOID string) []byte
		tag      func(commitOID string) []byte
		wantFail bool
		wantErr  string
	}{
		// -- trees
		{
			name: "a sorted tree passes",
			entries: []craftedEntry{
				{mode: "100644", name: "a.txt", oid: "@blob"},
				{mode: "40000", name: "sub", oid: "@dir"},
			},
		},
		{
			name: "an unordered tree is refused",
			entries: []craftedEntry{
				{mode: "100644", name: "b.txt", oid: "@blob"},
				{mode: "100644", name: "a.txt", oid: "@blob"},
			},
			wantFail: true,
			wantErr:  "not sorted",
		},
		{
			name: "a duplicated file name is refused",
			entries: []craftedEntry{
				{mode: "100644", name: "same.txt", oid: "@blob"},
				{mode: "100644", name: "same.txt", oid: "@blob"},
			},
			wantFail: true,
			wantErr:  "duplicate",
		},
		{
			name: "a file and a directory sharing a name are refused",
			entries: []craftedEntry{
				{mode: "100644", name: "dup", oid: "@blob"},
				{mode: "40000", name: "dup", oid: "@dir"},
			},
			wantFail: true,
			wantErr:  "duplicate",
		},
		{
			name:     "a zero-padded directory mode is refused",
			entries:  []craftedEntry{{mode: "040000", name: "sub", oid: "@dir"}},
			wantFail: true,
			wantErr:  "zero-padded mode",
		},
		{
			name:     "a non-canonical file mode is only warned about, like git",
			entries:  []craftedEntry{{mode: "10644", name: "f.txt", oid: "@blob"}},
			wantFail: false,
		},
		{
			name:     "an executable mode passes",
			entries:  []craftedEntry{{mode: "100755", name: "run.sh", oid: "@blob"}},
			wantFail: false,
		},
		{
			name:     "a symlink entry passes",
			entries:  []craftedEntry{{mode: "120000", name: "link", oid: "@blob"}},
			wantFail: false,
		},
		{
			name:     "an entry named .git is refused",
			entries:  []craftedEntry{{mode: "100644", name: ".git", oid: "@blob"}},
			wantFail: true,
			wantErr:  ".git",
		},
		{
			name:     "an entry named .GIT is refused",
			entries:  []craftedEntry{{mode: "100644", name: ".GIT", oid: "@blob"}},
			wantFail: true,
			wantErr:  ".git",
		},
		{
			name:     "an NTFS short name for .git is refused",
			entries:  []craftedEntry{{mode: "100644", name: "git~1", oid: "@blob"}},
			wantFail: true,
			wantErr:  "git~1",
		},
		{
			name:     "a name ending in a dot is accepted like git does",
			entries:  []craftedEntry{{mode: "100644", name: "keep.", oid: "@blob"}},
			wantFail: false,
		},
		{
			name:     "a name containing a slash is refused",
			entries:  []craftedEntry{{mode: "100644", name: "a/b.txt", oid: "@blob"}},
			wantFail: true,
			wantErr:  "slash",
		},
		{
			name:     "an empty entry name is refused",
			entries:  []craftedEntry{{mode: "100644", name: "", oid: "@blob"}},
			wantFail: true,
			wantErr:  "empty name",
		},
		{
			name:     "an entry named . is refused",
			entries:  []craftedEntry{{mode: "100644", name: ".", oid: "@blob"}},
			wantFail: true,
			wantErr:  `named "."`,
		},
		{
			name:     "an entry named .. is refused",
			entries:  []craftedEntry{{mode: "100644", name: "..", oid: "@blob"}},
			wantFail: true,
			wantErr:  `named ".."`,
		},
		// -- commits
		{
			name: "a commit without a committer is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("tree %s\nauthor %s\n\nsubject\n", treeOID, testIdent()))
			},
			wantFail: true,
			wantErr:  "committer",
		},
		{
			name: "a commit without an author is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("tree %s\ncommitter %s\n\nsubject\n", treeOID, testIdent()))
			},
			wantFail: true,
			wantErr:  "author",
		},
		{
			name: "a missing space before the date is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("tree %s\nauthor %s\ncommitter got test <test@example.com>%s %s\n\nsubject\n",
					treeOID, testIdent(), testWhen, testTZ))
			},
			wantFail: true,
			wantErr:  "space before its date",
		},
		{
			name: "a non-numeric date is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("tree %s\nauthor %s\ncommitter got test <test@example.com> tomorrow %s\n\nsubject\n",
					treeOID, testIdent(), testTZ))
			},
			wantFail: true,
			wantErr:  "non-numeric date",
		},
		{
			name:     "a timezone beyond +14 hours is accepted like git does",
			commit:   commitAtTimezone("+9999"),
			wantFail: false,
		},
		{
			name:     "a half-hour timezone passes",
			commit:   commitAtTimezone("-0730"),
			wantFail: false,
		},
		{
			name: "a commit whose tree line is not first is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("author %s\ncommitter %s\ntree %s\n\nsubject\n", testIdent(), testIdent(), treeOID))
			},
			wantFail: true,
			wantErr:  "first line",
		},
		{
			name: "a parent line that is not an object id is refused",
			commit: func(treeOID string) []byte {
				return []byte(fmt.Sprintf("tree %s\nparent deadbeef\nauthor %s\ncommitter %s\n\nsubject\n",
					treeOID, testIdent(), testIdent()))
			},
			wantFail: true,
			wantErr:  "object id",
		},
		// -- tags
		{
			name: "an annotated tag with a tagger passes",
			tag: func(commitOID string) []byte {
				return tagContent(commitOID, "commit", testIdent())
			},
			wantFail: false,
		},
		{
			name: "a tag without a tagger is only warned about, like git",
			tag: func(commitOID string) []byte {
				return tagContent(commitOID, "commit", "")
			},
			wantFail: false,
		},
		{
			name: "a tag with an unknown type is refused",
			tag: func(commitOID string) []byte {
				return tagContent(commitOID, "treeee", testIdent())
			},
			wantFail: true,
			wantErr:  "not an object type",
		},
		{
			name: "an empty tag name is only warned about, like git",
			tag: func(commitOID string) []byte {
				return []byte(fmt.Sprintf("object %s\ntype commit\ntag \ntagger %s\n\nannotated\n", commitOID, testIdent()))
			},
			wantFail: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gitDir := craftStrictRepo(t, tc.entries, tc.commit, tc.tag)

			// Canonical git's verdict is the definition. Read it first, so a
			// mismatch reports what git actually said.
			out, gitErr := gittest.GitOutput(filepath.Dir(gitDir), "fsck", "--strict", "--no-dangling", "--no-progress")
			localErr := NewBackend().Fsck(ctx, gitDir)
			requireVerdictsAgree(t, tc.wantFail, tc.wantErr, gitErr, out, localErr)
		})
	}
}

// requireVerdictsAgree pins the parity contract on one case: the built-in
// engine and real git must reach the same verdict on the same bytes, and
// when the case expects a refusal the built-in engine must name the rule it
// enforced.
func requireVerdictsAgree(t *testing.T, wantFail bool, wantErr string, gitErr error, gitOut string, localErr error) {
	t.Helper()
	if !wantFail {
		if gitErr != nil {
			t.Fatalf("git fsck --strict refused an object the case expects both engines to accept:\n%s", gitOut)
		}
		if localErr != nil {
			t.Fatalf("parity broken: the built-in engine refused what git accepts: %v", localErr)
		}
		return
	}
	if gitErr == nil {
		t.Fatalf("parity broken: git fsck --strict accepted the object (the built-in engine said %q); loosen the built-in engine instead:\n%s", localErr, gitOut)
	}
	if localErr == nil {
		t.Fatalf("parity broken: the built-in engine accepted what git refuses:\n%s", gitOut)
	}
	if wantErr != "" && !strings.Contains(localErr.Error(), wantErr) {
		t.Fatalf("the built-in engine failed for the wrong reason: %q does not name %q", localErr, wantErr)
	}
}

// craftStrictRepo builds an otherwise valid repository holding exactly one
// crafted object: the given tree entries (with @blob/@dir placeholders
// resolved), or a commit override, or an annotated tag hanging off an
// otherwise valid commit.
func craftStrictRepo(t *testing.T, entries []craftedEntry, commit, tag func(oid string) []byte) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	if _, err := Init(work, InitOptions{DefaultBranch: "main"}); err != nil {
		t.Fatalf("init: %v", err)
	}
	gitDir := filepath.Join(work, ".git")
	blobOID := writeLooseObject(t, gitDir, "blob", []byte("hello\n"))
	dirOID := writeLooseObject(t, gitDir, "tree", treeObject([]craftedEntry{
		{mode: "100644", name: "inner.txt", oid: blobOID},
	}))
	resolved := make([]craftedEntry, len(entries))
	for i, e := range entries {
		switch e.oid {
		case "@blob":
			e.oid = blobOID
		case "@dir":
			e.oid = dirOID
		}
		resolved[i] = e
	}
	treeOID := writeLooseObject(t, gitDir, "tree", treeObject(resolved))
	content := []byte(validCommitContent(treeOID))
	if commit != nil {
		content = commit(treeOID)
	}
	commitOID := writeLooseObject(t, gitDir, "commit", content)
	if tag != nil {
		tagOID := writeLooseObject(t, gitDir, "tag", tag(commitOID))
		writeLooseRef(t, gitDir, "refs/tags/v1", tagOID)
	}
	writeLooseRef(t, gitDir, "refs/heads/main", commitOID)
	return gitDir
}

// TestBackendFsckRefusesAPackedHostileTree packs a hostile graph with real
// git and feeds the pack to the built-in engine through the same ops the
// fetch path uses: index into a fresh mirror, reconcile the refs, then fsck.
// Indexing accepts the bytes (packing is not validation); fsck must refuse
// the repository.
func TestBackendFsckRefusesAPackedHostileTree(t *testing.T) {
	skipWithoutCanonicalGit(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "src")
	gittest.InitWorktree(t, src, "main")
	gitDir := filepath.Join(src, ".git")
	blobOID := writeLooseObject(t, gitDir, "blob", []byte("hello\n"))
	hostileOID := writeLooseObject(t, gitDir, "tree", treeObject([]craftedEntry{
		{mode: "100644", name: "b.txt", oid: blobOID},
		{mode: "100644", name: "a.txt", oid: blobOID},
	}))
	commitOID := writeLooseObject(t, gitDir, "commit", validCommitContent(hostileOID))
	gittest.Git(t, src, "update-ref", "refs/heads/main", commitOID)

	// The judge first: git must refuse the same repository, or the case
	// proves nothing about parity.
	if _, err := gittest.GitOutput(src, "fsck", "--strict", "--no-dangling", "--no-progress"); err == nil {
		t.Fatal("git fsck --strict accepted an unordered tree; parity broken the other way")
	}

	cmd := gittest.Command(t, src, "pack-objects", "--stdout", "--revs")
	cmd.Stdin = strings.NewReader(commitOID + "\n")
	pack, err := cmd.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}
	packPath := filepath.Join(root, "hostile.pack")
	if err := os.WriteFile(packPath, pack, 0o600); err != nil {
		t.Fatalf("write pack: %v", err)
	}

	backend := NewBackend()
	mirror := filepath.Join(root, "mirror.git")
	if err := backend.InitMirror(ctx, mirror); err != nil {
		t.Fatalf("InitMirror: %v", err)
	}
	if err := backend.IndexPack(ctx, mirror, packPath); err != nil {
		t.Fatalf("IndexPack: %v", err)
	}
	if err := backend.ReconcileRefs(ctx, mirror, "refs/heads/main", map[string]string{"refs/heads/main": commitOID}); err != nil {
		t.Fatalf("ReconcileRefs: %v", err)
	}
	err = backend.Fsck(ctx, mirror)
	if err == nil {
		t.Fatal("Fsck accepted a mirror holding a packed unordered tree")
	}
	if !strings.Contains(err.Error(), "not sorted") {
		t.Fatalf("Fsck failed for the wrong reason: %v", err)
	}
}

// validCommitContent is a commit both engines must accept: every header git
// requires, spelled the way git writes it.
func validCommitContent(treeOID string) []byte {
	return []byte(fmt.Sprintf("tree %s\nauthor %s\ncommitter %s\n\nsubject\n", treeOID, testIdent(), testIdent()))
}

// testIdent is the identity every valid commit and tag carries.
func testIdent() string {
	return fmt.Sprintf("got test <test@example.com> %s %s", testWhen, testTZ)
}

// commitAtTimezone builds a commit whose committer uses the given timezone.
func commitAtTimezone(tz string) func(treeOID string) []byte {
	return func(treeOID string) []byte {
		return []byte(fmt.Sprintf("tree %s\nauthor %s\ncommitter got test <test@example.com> %s %s\n\nsubject\n",
			treeOID, testIdent(), testWhen, tz))
	}
}

// tagContent renders an annotated tag with the given target type and tagger;
// an empty tagger omits the line.
func tagContent(objectOID, typ, tagger string) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "object %s\ntype %s\ntag v1\n", objectOID, typ)
	if tagger != "" {
		fmt.Fprintf(&buf, "tagger %s\n", tagger)
	}
	buf.WriteString("\nannotated\n")
	return buf.Bytes()
}

// writeLooseObject stores content as a loose object of typ under gitDir and
// returns its object id.
func writeLooseObject(t *testing.T, gitDir, typ string, content []byte) string {
	t.Helper()
	var payload bytes.Buffer
	fmt.Fprintf(&payload, "%s %d\x00", typ, len(content))
	payload.Write(content)
	sum := sha1.Sum(payload.Bytes())
	oid := hex.EncodeToString(sum[:])
	dir := filepath.Join(gitDir, "objects", oid[:2])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(payload.Bytes()); err != nil {
		t.Fatalf("compress object: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("compress object: %v", err)
	}
	path := filepath.Join(dir, oid[2:])
	if err := os.WriteFile(path, compressed.Bytes(), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return oid
}

// treeObject renders tree entries the way git stores them; oids must be
// 40-hex strings the craft helpers produced.
func treeObject(entries []craftedEntry) []byte {
	var buf bytes.Buffer
	for _, e := range entries {
		raw, err := hex.DecodeString(e.oid)
		if err != nil || len(raw) != oidRawBytes {
			panic(fmt.Sprintf("test bug: %q is not a 40-hex object id", e.oid))
		}
		buf.WriteString(e.mode)
		buf.WriteByte(' ')
		buf.WriteString(e.name)
		buf.WriteByte(0)
		buf.Write(raw)
	}
	return buf.Bytes()
}

// writeLooseRef writes a loose ref file pointing at oid.
func writeLooseRef(t *testing.T, gitDir, name, oid string) {
	t.Helper()
	path := filepath.Join(gitDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(oid+"\n"), 0o644); err != nil {
		t.Fatalf("write ref %s: %v", name, err)
	}
}

// skipWithoutCanonicalGit skips tests whose entire subject is matching real
// git: without the judge there is nothing to compare against.
func skipWithoutCanonicalGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("canonical git is not on PATH; nothing to compare against")
	}
}
