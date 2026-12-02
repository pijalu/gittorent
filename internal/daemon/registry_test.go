// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// publisherFixture builds a minimal publisher git directory: a got publisher
// record naming repository "demo" plus one data file and its metainfo bytes.
// The metainfo bytes need not be complete torrents for registry tests; source
// classification reads state.json only.
func publisherFixture(t *testing.T, root, name, repository string) string {
	t.Helper()
	gitDir := filepath.Join(root, name)
	stateDir := state.PublisherDir(gitDir)
	if err := os.MkdirAll(filepath.Join(stateDir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if err := key.WriteFile(filepath.Join(stateDir, publish.KeyPath)); err != nil {
		t.Fatal(err)
	}
	p := &state.Publisher{
		Format:     state.Format,
		Repository: repository,
		Sequence:   1,
	}
	if err := p.Save(stateDir); err != nil {
		t.Fatal(err)
	}
	return gitDir
}

// cacheFixture builds a minimal cache root holding one repository.
func cacheFixture(t *testing.T, root, repository string) string {
	t.Helper()
	cacheRoot := filepath.Join(root, "cache")
	if err := os.MkdirAll(filepath.Join(cacheRoot, "repos", repository), 0o700); err != nil {
		t.Fatal(err)
	}
	return cacheRoot
}

func TestRegistryAddPublisher(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatalf("add publisher: %v", err)
	}
	assertPublisherRecord(t, rec)

	// Adding the same source again is idempotent: same record, no duplicate.
	again, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatalf("re-add: %v", err)
	}
	if again.ID != rec.ID || again.Source != rec.Source {
		t.Fatalf("re-add returned %+v, want the original %+v", again, rec)
	}
	if got := len(reg.List()); got != 1 {
		t.Fatalf("list after re-add = %d records, want 1", got)
	}
}

// assertPublisherRecord checks the invariants of a freshly registered
// publisher record: enabled, named, and identified by the repository ID got
// already derives from the signing key.
func assertPublisherRecord(t *testing.T, rec *Repository) {
	t.Helper()
	if rec.Kind != KindPublisher {
		t.Fatalf("kind = %q, want publisher", rec.Kind)
	}
	if rec.Repository != "demo" {
		t.Fatalf("repository = %q, want demo", rec.Repository)
	}
	if rec.URI == "" || rec.ID == "" {
		t.Fatalf("URI = %q, ID = %q, want both set", rec.URI, rec.ID)
	}
	if !rec.Enabled {
		t.Fatal("record must default to enabled")
	}
	// The URI of a publisher record is the canonical repository identity: the
	// got1 repository ID derived from the signing key.
	if rec.URI != rec.ID {
		t.Fatalf("publisher URI %q must equal ID %q", rec.URI, rec.ID)
	}
}

func TestRegistryAddPublisherRequiresPublisherState(t *testing.T) {
	root := t.TempDir()
	// A plain Git repository with no got publication is not signed or
	// published merely because it is registered: classification must refuse it.
	gitDir := filepath.Join(root, "plain.git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.AddPath(gitDir); err == nil {
		t.Fatal("add of a plain git directory must fail")
	}

	// A missing path fails too: registration never invents a source.
	if _, err := reg.AddPath(filepath.Join(root, "absent.git")); err == nil {
		t.Fatal("add of a missing path must fail")
	}
}

func TestRegistryAddCacheRoot(t *testing.T) {
	root := t.TempDir()
	cacheRoot := cacheFixture(t, root, "demo")
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(cacheRoot)
	if err != nil {
		t.Fatalf("add cache: %v", err)
	}
	if rec.Kind != KindCache {
		t.Fatalf("kind = %q, want cache", rec.Kind)
	}
	if len(rec.Repositories) != 1 || rec.Repositories[0] != "demo" {
		t.Fatalf("repositories = %v, want [demo]", rec.Repositories)
	}
	if rec.URI == "" || rec.ID == "" {
		t.Fatalf("URI = %q, ID = %q, want both set", rec.URI, rec.ID)
	}
}

func TestRegistrySurvivesRestart(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	path := NewLayout(root).Registry
	reg, err := OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh registry instance — the daemon restarting — sees the same
	// record with the same stable ID.
	reg2, err := OpenRegistry(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := reg2.Get(rec.ID)
	if !ok {
		t.Fatalf("record %s lost across reopen", rec.ID)
	}
	if got.Source != rec.Source || got.Repository != rec.Repository {
		t.Fatalf("reopened record %+v, want %+v", got, rec)
	}
}

func TestRegistryRefusesBadState(t *testing.T) {
	root := t.TempDir()
	path := NewLayout(root).Registry
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRegistry(path); err == nil {
		t.Fatal("open of a corrupt registry must fail")
	}
	// A newer format is refused, not guessed at.
	newer := fmt.Sprintf(`{"format":%d,"repositories":[]}`, FormatVersion+1)
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRegistry(path); err == nil {
		t.Fatal("open of a newer registry format must fail")
	}
}

func TestRegistryConcurrentWritersStayValid(t *testing.T) {
	root := t.TempDir()
	path := NewLayout(root).Registry
	reg, err := OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			gitDir := publisherFixture(t, root, fmt.Sprintf("repo%d", i), fmt.Sprintf("demo%d", i))
			if _, err := reg.AddPath(gitDir); err != nil {
				t.Errorf("add %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	// Whatever the interleaving, the file on disk is complete and loadable.
	reg2, err := OpenRegistry(path)
	if err != nil {
		t.Fatalf("reopen after concurrent writes: %v", err)
	}
	if got := len(reg2.List()); got != 8 {
		t.Fatalf("records = %d, want 8", got)
	}
}

func TestRegistrySymlinkPathIsCanonical(t *testing.T) {
	root := t.TempDir()
	if os.Getenv("GOT_TEST_NO_SYMLINK") == "1" {
		t.Skip("symlinks unavailable")
	}
	gitDir := publisherFixture(t, root, "repo", "demo")
	link := filepath.Join(root, "link-to-repo")
	if err := os.Symlink(gitDir, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	viaLink, err := reg.AddPath(link)
	if err != nil {
		t.Fatalf("add via symlink: %v", err)
	}
	direct, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatalf("add direct: %v", err)
	}
	// Both spellings describe one repository: one record, canonical source.
	if viaLink.ID != direct.ID {
		t.Fatalf("symlink path produced %s, direct produced %s; want one record", viaLink.ID, direct.ID)
	}
	if filepath.IsAbs(viaLink.Source) == false {
		t.Fatalf("source %q is not absolute", viaLink.Source)
	}
	if viaLink.Source != direct.Source {
		t.Fatalf("sources differ: %q vs %q", viaLink.Source, direct.Source)
	}
}

func TestRegistryRemoveAndNotFound(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Remove(rec.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := reg.Get(rec.ID); ok {
		t.Fatal("record still present after remove")
	}
	if _, err := reg.Remove(rec.ID); err == nil {
		t.Fatal("second remove must report not found")
	}
}

func TestRegistryDegradedMarksMissingSource(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Degraded {
		t.Fatal("fresh record must not be degraded")
	}
	assertDegradedOnMissing(t, reg, rec.ID, gitDir)
	assertRecoveredOnReturn(t, reg, rec.ID, gitDir)
}

// assertDegradedOnMissing removes the source and requires the record to
// degrade with the observed error, never to vanish.
func assertDegradedOnMissing(t *testing.T, reg *Registry, id, gitDir string) {
	t.Helper()
	if err := os.RemoveAll(gitDir); err != nil {
		t.Fatal(err)
	}
	if err := reg.CheckSources(); err != nil {
		t.Fatalf("check sources: %v", err)
	}
	got, ok := reg.Get(id)
	if !ok {
		t.Fatal("record vanished instead of degrading")
	}
	if !got.Degraded || got.LastError == "" {
		t.Fatalf("record %+v, want degraded with a last error", got)
	}
}

// assertRecoveredOnReturn restores the source and requires the degradation
// to clear.
func assertRecoveredOnReturn(t *testing.T, reg *Registry, id, gitDir string) {
	t.Helper()
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := &state.Publisher{Format: state.Format, Repository: "demo", Sequence: 1}
	if err := p.Save(state.PublisherDir(gitDir)); err != nil {
		t.Fatal(err)
	}
	if err := reg.CheckSources(); err != nil {
		t.Fatalf("check sources again: %v", err)
	}
	got, _ := reg.Get(id)
	if got.Degraded {
		t.Fatalf("record still degraded after the source returned: %+v", got)
	}
}

func TestRegistryDisableKeepsRecord(t *testing.T) {
	root := t.TempDir()
	gitDir := publisherFixture(t, root, "repo", "demo")
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reg.AddPath(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetEnabled(rec.ID, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	got, ok := reg.Get(rec.ID)
	if !ok {
		t.Fatal("disable removed the record")
	}
	if got.Enabled {
		t.Fatal("record still enabled")
	}
	if err := reg.SetEnabled(rec.ID, true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if got, _ = reg.Get(rec.ID); !got.Enabled {
		t.Fatal("record still disabled")
	}
}
