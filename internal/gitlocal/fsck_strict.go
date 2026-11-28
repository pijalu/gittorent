// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitlocal

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
)

// This file implements the part of `git fsck --strict` that plain re-hashing
// cannot see: the checks git applies to a well-hashed object's CONTENT. A
// malicious pack can carry objects whose bytes hash to the oid they are stored
// under while violating Git's format rules — unordered trees, zero-padded
// file modes, duplicate entry names, commits with a missing or malformed
// identity, dates git refuses. Canonical git rejects such objects; the
// built-in engine must refuse them too, or a publication git would reject
// could pass verification on a machine without git.
//
// Parity is with git's verdict — the exit code of `git fsck --strict` — not
// with its warnings: git reports several shapes (a non-canonical file mode,
// a tag without a tagger, an empty tag name, a timezone beyond ±14 hours) as
// warnings it still accepts, and the built-in engine accepts them for the
// same reason. A publication canonical git takes must not fail verification
// only because git is absent, and a pack git refuses must never pass. The
// tests in fsck_strict_test.go run real `git fsck --strict` over every
// crafted case to keep the two engines in agreement.

// Object IDs are SHA-1 everywhere in got: the repository format check refuses
// anything else, so the strict checks can pin the two oid spellings.
const (
	// oidHexLength is the length of a hexadecimal SHA-1 object id.
	oidHexLength = 40
	// oidRawBytes is the length of a binary SHA-1 object id inside a tree.
	oidRawBytes = 20
)

// strictObject applies the fsck --strict content checks to one object. The
// content is the exact byte sequence verifyObject already proved hashes to
// hash, so the checks below see the stored bytes.
func strictObject(typ plumbing.ObjectType, hash plumbing.Hash, content []byte) error {
	switch typ {
	case plumbing.TreeObject:
		return strictTree(hash, content)
	case plumbing.CommitObject:
		return strictCommit(hash, content)
	case plumbing.TagObject:
		return strictTag(hash, content)
	default:
		return nil
	}
}

// treeEntry is one decoded entry of a tree object. The mode is the parsed
// octal value: parity keeps non-canonical spellings — what git reports as
// its badFilemode warning — while rejecting the zero-padded ones --strict
// refuses.
type treeEntry struct {
	mode uint32
	name string
}

// strictTree enforces git's tree grammar: modes spelled the way git accepts
// them (octal, never zero-padded), entries in git's sort order (directories
// compare as "name/"), no duplicate names — compared raw, so a file and a
// directory may not share a name, the way git's duplicateEntries works —
// and entry names git accepts. Entries are parsed from the raw bytes rather
// than through go-git's decoder, because the decoder forgives several shapes
// git --strict refuses — the point of the check is to reject what the
// decoder forgives.
func strictTree(hash plumbing.Hash, content []byte) error {
	entries, err := parseTreeEntries(hash, content)
	if err != nil {
		return err
	}
	for i, entry := range entries {
		if err := strictTreeName(hash, entry.name); err != nil {
			return err
		}
		if i == 0 {
			continue
		}
		prev := entries[i-1]
		if prev.name == entry.name {
			return fmt.Errorf("object %s: tree contains duplicate entries named %q", hash, entry.name)
		}
		if treeSortName(prev) > treeSortName(entry) {
			return fmt.Errorf("object %s: tree is not sorted: %q after %q", hash, entry.name, prev.name)
		}
	}
	return nil
}

// parseTreeEntries decodes "<mode> <name>\0<oid>" records from a tree object.
func parseTreeEntries(hash plumbing.Hash, content []byte) ([]treeEntry, error) {
	var entries []treeEntry
	for pos := 0; pos < len(content); {
		space := indexByte(content[pos:], ' ')
		if space < 0 {
			return nil, fmt.Errorf("object %s: tree entry has no mode/name separator", hash)
		}
		space += pos
		mode, err := parseTreeMode(hash, string(content[pos:space]))
		if err != nil {
			return nil, err
		}
		rest := content[space+1:]
		zero := indexByte(rest, 0)
		if zero < 0 {
			return nil, fmt.Errorf("object %s: tree entry name is not nul-terminated", hash)
		}
		name := string(rest[:zero])
		oidEnd := space + 1 + zero + 1 + oidRawBytes
		if oidEnd > len(content) {
			return nil, fmt.Errorf("object %s: tree entry %q has a truncated object id", hash, name)
		}
		entries = append(entries, treeEntry{mode: mode, name: name})
		pos = oidEnd
	}
	return entries, nil
}

// parseTreeMode parses one entry's mode the way git does — octal digits —
// and refuses the shapes git's tree handling refuses: empty or oversized
// spellings and the zero-padded forms (--strict turns that old git bug into
// zeroPaddedFilemode). Modes that are merely non-canonical, like "10644",
// are kept: git reports them as its badFilemode warning and still accepts
// the tree, and the built-in engine must not refuse what git accepts.
func parseTreeMode(hash plumbing.Hash, raw string) (uint32, error) {
	if raw == "" || len(raw) > 6 {
		return 0, fmt.Errorf("object %s: tree entry has an invalid mode %q", hash, raw)
	}
	if raw[0] == '0' {
		return 0, fmt.Errorf("object %s: tree entry has a zero-padded mode %q", hash, raw)
	}
	var mode uint32
	for _, c := range raw {
		if c < '0' || c > '7' {
			return 0, fmt.Errorf("object %s: tree entry has an invalid mode %q", hash, raw)
		}
		mode = mode<<3 | uint32(c-'0')
	}
	return mode, nil
}

// strictTreeName refuses the names git never allows in a tree: empty, "." or
// "..", anything containing a slash (which would break path resolution) or a
// nul byte (which would truncate the entry), and every spelling that
// resolves to ".git" on a case- or shortname-insensitive filesystem — git's
// hasDotgit rejects all of them, and so must the built-in engine.
func strictTreeName(hash plumbing.Hash, name string) error {
	switch {
	case name == "":
		return fmt.Errorf("object %s: tree entry has an empty name", hash)
	case name == "." || name == "..":
		return fmt.Errorf("object %s: tree entry is named %q", hash, name)
	case strings.Contains(name, "/"):
		return fmt.Errorf("object %s: tree entry name %q contains a slash", hash, name)
	case strings.ContainsRune(name, 0):
		return fmt.Errorf("object %s: tree entry name contains a nul byte", hash)
	case isDotGitVariant(name):
		return fmt.Errorf("object %s: tree entry is named %q", hash, name)
	}
	return nil
}

// isDotGitVariant reports whether name resolves to ".git" the way git's
// hasDotgit decides: any case spelling of ".git" (Windows, HFS and most Linux
// filesystems fold case or treat ".GIT" as the same name), with trailing
// dots or spaces (which Windows and HFS strip), or the NTFS 8.3 short name
// "git~1". Names that merely end in a dot ("keep.") are legal — git accepts
// them, and so does the built-in engine.
func isDotGitVariant(name string) bool {
	trimmed := strings.TrimRight(name, ". ")
	return strings.EqualFold(trimmed, ".git") || strings.EqualFold(trimmed, "git~1")
}

// treeSortName renders a name the way git compares it inside a tree: byte
// order, with a directory's name compared as if it ended in a slash.
func treeSortName(e treeEntry) string {
	if e.mode&0o170000 == 0o040000 {
		return e.name + "/"
	}
	return e.name
}

// headerLine is one logical line of a commit or tag header. gpgsig and
// mergetag carry multi-line values whose continuation lines start with a
// space; the fold flag records that such lines were consumed.
type headerLine struct {
	key   string
	value string
	fold  bool
}

// parseHeader splits the header block of a commit or tag (everything before
// the first blank line) into logical lines, folding continuation lines into
// the entry they continue the way git's parser does.
func parseHeader(hash plumbing.Hash, content []byte) ([]headerLine, error) {
	text := string(content)
	if end := strings.Index(text, "\n\n"); end >= 0 {
		text = text[:end]
	}
	var lines []headerLine
	for _, raw := range strings.Split(text, "\n") {
		if strings.HasPrefix(raw, " ") {
			if len(lines) == 0 {
				return nil, fmt.Errorf("object %s: header starts with a continuation line", hash)
			}
			lines[len(lines)-1].fold = true
			continue
		}
		space := strings.IndexByte(raw, ' ')
		if space <= 0 {
			return nil, fmt.Errorf("object %s: header line %q has no key", hash, raw)
		}
		lines = append(lines, headerLine{key: raw[:space], value: raw[space+1:]})
	}
	return lines, nil
}

// countKey counts the header lines carrying key.
func countKey(lines []headerLine, key string) int {
	n := 0
	for _, l := range lines {
		if l.key == key {
			n++
		}
	}
	return n
}

// firstValue returns the value of the first header line with key.
func firstValue(lines []headerLine, key string) string {
	for _, l := range lines {
		if l.key == key {
			return l.value
		}
	}
	return ""
}

// strictCommit enforces git's commit grammar: tree first, exactly one of it
// and of author and committer, parent lines spelled correctly, and ident lines
// in the "Name <email> <unix-time> <timezone>" shape git's strict mode
// demands.
func strictCommit(hash plumbing.Hash, content []byte) error {
	lines, err := parseHeader(hash, content)
	if err != nil {
		return err
	}
	if n := countKey(lines, "tree"); n != 1 {
		return fmt.Errorf("object %s: %d tree headers, want exactly 1", hash, n)
	}
	if lines[0].key != "tree" {
		return fmt.Errorf("object %s: the tree header is not the commit's first line", hash)
	}
	if err := strictOIDValues(hash, "parent", lines); err != nil {
		return err
	}
	for _, key := range []string{"author", "committer"} {
		if n := countKey(lines, key); n != 1 {
			return fmt.Errorf("object %s: %d %s headers, want exactly 1", hash, n, key)
		}
		if err := strictIdent(hash, key, firstValue(lines, key)); err != nil {
			return err
		}
	}
	return strictOIDValues(hash, "tree", lines)
}

// strictOIDValues checks every line carrying key names a 40-hex object id.
func strictOIDValues(hash plumbing.Hash, key string, lines []headerLine) error {
	for _, l := range lines {
		if l.key != key {
			continue
		}
		if len(l.value) != oidHexLength || !isLowerHex(l.value) {
			return fmt.Errorf("object %s: %s header names %q, which is not an object id", hash, key, l.value)
		}
	}
	return nil
}

// strictTag enforces git's annotated-tag grammar: object, type and tag
// headers are required, the target must be an object id, and the named type
// must be a real object type. The tagger identity is validated when present;
// a tag without one is what git reports as its missingTaggerEntry warning
// and still accepts, so the built-in engine accepts it too.
func strictTag(hash plumbing.Hash, content []byte) error {
	lines, err := parseHeader(hash, content)
	if err != nil {
		return err
	}
	for _, key := range []string{"object", "type", "tag"} {
		if n := countKey(lines, key); n != 1 {
			return fmt.Errorf("object %s: %d %s headers, want exactly 1", hash, n, key)
		}
	}
	if err := strictOIDValues(hash, "object", lines); err != nil {
		return err
	}
	switch firstValue(lines, "type") {
	case "commit", "tree", "blob", "tag":
	default:
		return fmt.Errorf("object %s: type header names %q, which is not an object type", hash, firstValue(lines, "type"))
	}
	if countKey(lines, "tagger") == 0 {
		return nil
	}
	return strictIdent(hash, "tagger", firstValue(lines, "tagger"))
}

// strictIdent validates "Name <email> <unix-time> <timezone>" the way git's
// strict mode does: a space before the email unless the name is empty, a
// space before a numeric timestamp (missingSpaceBeforeDate), digits only
// (badDate), and a four-digit signed offset (badTimezone).
func strictIdent(hash plumbing.Hash, key, value string) error {
	open := strings.IndexByte(value, '<')
	if open < 0 {
		return fmt.Errorf("object %s: %s identity %q has no email", hash, key, value)
	}
	if open > 0 && value[open-1] != ' ' {
		return fmt.Errorf("object %s: %s identity %q has no space before its email", hash, key, value)
	}
	close := strings.IndexByte(value[open:], '>')
	if close < 0 {
		return fmt.Errorf("object %s: %s identity %q has an unterminated email", hash, key, value)
	}
	rest := value[open+close+1:]
	if !strings.HasPrefix(rest, " ") {
		return fmt.Errorf("object %s: %s identity %q has no space before its date", hash, key, value)
	}
	fields := strings.Fields(rest)
	if len(fields) != 2 {
		return fmt.Errorf("object %s: %s identity %q does not end in a date and a timezone", hash, key, value)
	}
	if _, err := strconv.ParseInt(fields[0], 10, 64); err != nil {
		return fmt.Errorf("object %s: %s identity has a non-numeric date %q", hash, key, fields[0])
	}
	if err := strictTimezone(fields[1]); err != nil {
		return fmt.Errorf("object %s: %s identity has an invalid timezone %q: %v", hash, key, fields[1], err)
	}
	return nil
}

// strictTimezone accepts the shapes git's fsck accepts: a sign followed by
// four digits. The range is not checked — git accepts any +hhmm spelling,
// including offsets beyond ±14 hours.
func strictTimezone(tz string) error {
	if len(tz) != 5 {
		return fmt.Errorf("want +hhmm or -hhmm")
	}
	if tz[0] != '+' && tz[0] != '-' {
		return fmt.Errorf("missing sign")
	}
	for _, c := range tz[1:] {
		if c < '0' || c > '9' {
			return fmt.Errorf("not a digit")
		}
	}
	return nil
}

// isLowerHex reports whether s is a lowercase hexadecimal string.
func isLowerHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return len(s) > 0
}

// indexByte returns the position of c in b, or -1.
func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}
