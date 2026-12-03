// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/pijalu/gittorent/internal/dhtx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/pointer"
	"github.com/pijalu/gittorent/internal/source"
)

// TestForReadsAFileWithAGot1Name proves the disk wins over prefix routing: a
// pointer document saved under a name that starts with `got1` resolves as the
// file it is, not as a repository ID to search the DHT for. GOT_DHT=off makes
// that provable without a network: had the locator been routed to the DHT, For
// would refuse with dhtx.ErrDiscoveryOff, and it does not.
func TestForReadsAFileWithAGot1Name(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOT_DHT", "off")
	if err := os.WriteFile(filepath.Join(dir, "got1pub.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write pointer: %v", err)
	}
	resolved, err := source.For("got1pub.json", dir, 0, nil)
	if err != nil {
		t.Fatalf("For(got1pub.json): %v", err)
	}
	file, ok := resolved.(pointer.FileResolver)
	if !ok {
		t.Fatalf("For(got1pub.json) returned %T, want a pointer resolver", resolved)
	}
	if file.Path != "got1pub.json" {
		t.Fatalf("resolver path %q, want the file that exists", file.Path)
	}
}

// TestForStillRoutesARepositoryIDToTheDHT proves the fix did not swallow the
// name-only form: a well-formed repository ID that names no file goes to the DHT
// resolver, which — with discovery off — refuses loudly instead of binding a socket.
func TestForStillRoutesARepositoryIDToTheDHT(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOT_DHT", "off")
	got2, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	for _, repoID := range []string{identity.RepoIDFromPublic(make([]byte, 32)), got2.ID()} {
		_, err := source.For(repoID, dir, 0, nil)
		if !errors.Is(err, dhtx.ErrDiscoveryOff) {
			t.Fatalf("For(%q) error %v, want dhtx.ErrDiscoveryOff from the DHT path", repoID, err)
		}
	}
}

// TestForRefusesAGot1StringThatIsNeither proves a `got1…` locator that is neither
// a file nor a well-formed ID is refused with the expected shape, instead of
// starting a DHT search for a key that cannot exist.
func TestForRefusesAGot1StringThatIsNeither(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOT_DHT", "off")
	for _, bad := range []string{"got1oops.json", "got1", "got1" + "!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!", "got2", "got2oops.json"} {
		_, err := source.For(bad, dir, 0, nil)
		if err == nil {
			t.Fatalf("For(%q) was accepted", bad)
		}
		if !errors.Is(err, identity.ErrBadRepoID) {
			t.Fatalf("For(%q) error %v, want a repository id refusal", bad, err)
		}
	}
}

// TestForFileSchemeNamesTheDocument proves an explicit file: URL is stripped
// before routing, so `file:out.torrent` reaches the torrent source under its real
// path instead of failing to read a file literally called `file:out.torrent`.
func TestForFileSchemeNamesTheDocument(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOT_DHT", "off")
	if err := os.WriteFile(filepath.Join(dir, "out.torrent"), []byte("junk"), 0o600); err != nil {
		t.Fatalf("write torrent: %v", err)
	}
	if _, err := source.For("file:"+filepath.Join(dir, "out.torrent"), dir, 0, nil); err == nil {
		t.Fatal("For(file:…out.torrent) accepted junk as a torrent document")
	}
}

// TestNamesFileRejectsDirectories proves a directory named like a repository ID
// does not stop the ID from resolving through the DHT: only a regular file wins.
func TestNamesFileRejectsDirectories(t *testing.T) {
	dir := t.TempDir()
	repoID := identity.RepoIDFromPublic(make([]byte, 32))
	if err := os.Mkdir(filepath.Join(dir, repoID), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Chdir(dir)
	if source.NamesFile(repoID) {
		t.Fatalf("NamesFile(%q) accepted a directory", repoID)
	}
	if !source.IsRepoID(repoID) {
		t.Fatalf("IsRepoID(%q) refused a well-formed id", repoID)
	}
}
