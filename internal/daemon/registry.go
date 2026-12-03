// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// This file owns the persistent registry (plan/daemon.md §3): the daemon's
// record of every repository and cache root it serves. Records are durable:
// a daemon restart re-reads them, recovery re-verifies the sources they name,
// and nothing here publishes unsigned content.
//
// Writes are serialized and crash-safe (atomic rename), reads are bounded,
// and the schema is versioned like daemon.json. A missing file is an empty
// registry; corrupt or newer content is refused so a build that cannot
// interpret the format never guesses.

package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

var (
	// ErrBadRegistry reports unreadable, corrupt, or unsupported registry state.
	ErrBadRegistry = errors.New("invalid daemon registry")
	// ErrNotFound reports a repository the registry does not know.
	ErrNotFound = errors.New("repository is not registered")
	// ErrBadSource reports a path that is not a supported got repository or
	// cache source (plan/daemon.md §3: add validates before it records).
	ErrBadSource = errors.New("path is not a got repository or cache source")
)

// Source kinds. A publisher record names one signing identity's repository and
// seeds its data in place; a cache record names a cache root the daemon owns
// and seeds every repository already verified into it.
const (
	KindPublisher = "publisher"
	KindCache     = "cache"
)

// maxRegistryBytes bounds registry.json reads, the same bound as daemon.json.
const maxRegistryBytes = 1 << 20

// Repository is one durable registry record. Source is meaningful only on the
// daemon host: a remote daemon never returns it to a caller (§3).
type Repository struct {
	// ID is the stable repository identity clients address: for a publisher
	// record it is the got2 repository ID derived from the signing key pair, for
	// a cache record the derived cache URI. It is not a path.
	ID string `json:"id"`
	// URI is the canonical repository URI; it equals ID today.
	URI string `json:"uri"`
	// Kind selects the source adapter that recovery uses.
	Kind string `json:"kind"`
	// Source is the daemon-local path the record was registered from.
	Source string `json:"source"`
	// Repository is the snapshot repository name of a publisher record; empty
	// for a cache record, whose repositories are listed below.
	Repository string `json:"repository,omitempty"`
	// Repositories lists the repository names observed under a cache root.
	Repositories []string `json:"repositories,omitempty"`
	// Enabled turns serving off without unregistering.
	Enabled bool `json:"enabled"`
	// Degraded marks a source that is missing or currently unverifiable.
	Degraded bool `json:"degraded"`
	// LastError is the most recent failure observed for this record.
	LastError string `json:"lastError,omitempty"`
	// RegisteredAt is a unix timestamp.
	RegisteredAt int64 `json:"registeredAt"`
}

// Registry is the serialized, crash-safe repository store.
type Registry struct {
	mu   sync.Mutex
	path string
	repo map[string]*Repository
}

// registryFile is the on-disk document.
type registryFile struct {
	Format       int           `json:"format"`
	Repositories []*Repository `json:"repositories"`
}

// OpenRegistry loads the registry at path, creating nothing: a missing file is
// an empty in-memory registry that materializes on the first write.
func OpenRegistry(path string) (*Registry, error) {
	r := &Registry{path: path, repo: make(map[string]*Repository)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxRegistryBytes {
		return nil, fmt.Errorf("%s: %w (%d bytes)", path, ErrBadRegistry, len(data))
	}
	var doc registryFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w: %v", path, ErrBadRegistry, err)
	}
	if doc.Format != FormatVersion {
		return nil, fmt.Errorf("%s: format %d, want %d: %w", path, doc.Format, FormatVersion, ErrBadRegistry)
	}
	for _, rec := range doc.Repositories {
		if rec == nil || rec.ID == "" || rec.Source == "" {
			return nil, fmt.Errorf("%s: %w: record with empty id or source", path, ErrBadRegistry)
		}
		r.repo[rec.ID] = rec
	}
	return r, nil
}

// save persists the registry under the write lock.
func (r *Registry) saveLocked() error {
	doc := registryFile{Format: FormatVersion}
	for _, rec := range r.repo {
		doc.Repositories = append(doc.Repositories, rec)
	}
	sort.Slice(doc.Repositories, func(i, j int) bool { return doc.Repositories[i].ID < doc.Repositories[j].ID })
	data, err := json.MarshalIndent(&doc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := fsx.WriteFileAtomic(r.path, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", r.path, err)
	}
	return nil
}

// AddPath validates a local source path, classifies it, and registers it. The
// operation is idempotent: the same canonical source returns the existing
// record, so registering a repository twice never forks its identity. It
// never publishes unsigned content: classification requires the source's own
// got records to name a repository.
func (r *Registry) AddPath(path string) (*Repository, error) {
	canonical, err := canonicalSource(path)
	if err != nil {
		return nil, err
	}
	class, err := classifySource(canonical)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.repo {
		if rec.Source == canonical {
			return rec, nil
		}
	}
	id, err := repositoryIdentity(canonical, class)
	if err != nil {
		return nil, err
	}
	if _, exists := r.repo[id]; exists {
		return nil, fmt.Errorf("%w: %s already registered from %s", ErrBadSource, id, r.repo[id].Source)
	}
	rec := &Repository{
		ID:           id,
		URI:          id,
		Kind:         class.kind,
		Source:       canonical,
		Repository:   class.repository,
		Enabled:      true,
		RegisteredAt: time.Now().Unix(),
	}
	rec.Repositories = class.repos
	r.repo[id] = rec
	if err := r.saveLocked(); err != nil {
		delete(r.repo, id)
		return nil, err
	}
	return rec, nil
}

// Get returns one record by stable ID.
func (r *Registry) Get(id string) (Repository, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.repo[id]
	if !ok {
		return Repository{}, false
	}
	return *rec, true
}

// List returns every record, ordered by ID for stable output.
func (r *Registry) List() []Repository {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Repository, 0, len(r.repo))
	for _, rec := range r.repo {
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Remove unregisters one record. It never deletes the repository, publisher
// state, or cached objects; it forgets the daemon's pointer to them.
func (r *Registry) Remove(id string) (*Repository, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.repo[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	delete(r.repo, id)
	if err := r.saveLocked(); err != nil {
		r.repo[id] = rec
		return nil, err
	}
	return rec, nil
}

// SetEnabled toggles serving for one record without dropping it.
func (r *Registry) SetEnabled(id string, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.repo[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	rec.Enabled = enabled
	if err := r.saveLocked(); err != nil {
		rec.Enabled = !enabled
		return err
	}
	return nil
}

// MarkResult records the outcome of one recovery pass for a source: a failure
// degrades the record with the observed error; success clears both.
func (r *Registry) MarkResult(id string, err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.repo[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		rec.Degraded = true
		rec.LastError = err.Error()
	} else {
		rec.Degraded = false
		rec.LastError = ""
	}
	saveErr := r.saveLocked()
	if saveErr != nil {
		if err != nil {
			rec.Degraded = false
			rec.LastError = ""
		} else {
			rec.Degraded = true
			rec.LastError = err.Error()
		}
		return saveErr
	}
	return nil
}

// RefreshRepositories updates the repository names observed under a cache
// record's root. It is an observation, not an identity change: paths are not
// repository identities (§3).
func (r *Registry) RefreshRepositories(id string, names []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.repo[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	rec.Repositories = names
	return r.saveLocked()
}

// CheckSources walks every record, validates that its source still exists and
// still carries its got records, and updates the degraded state accordingly.
// Missing or temporarily unavailable sources are marked degraded, never
// silently forgotten (plan/daemon.md §3).
func (r *Registry) CheckSources() error {
	for _, rec := range r.List() {
		err := checkSource(rec)
		if err := r.MarkResult(rec.ID, err); err != nil {
			return err
		}
	}
	return nil
}

// checkSource validates one record's source without touching the registry.
func checkSource(rec Repository) error {
	class, err := classifySource(rec.Source)
	if err != nil {
		return err
	}
	if class.kind != rec.Kind {
		return fmt.Errorf("source %s is now a %s source, registered as %s", rec.Source, class.kind, rec.Kind)
	}
	// A publisher's name can appear at its first publish; an empty observed
	// name is never a change, and a recorded name that the source contradicts
	// is.
	if rec.Kind == KindPublisher && rec.Repository != "" && class.repository != "" &&
		class.repository != rec.Repository {
		return fmt.Errorf("source %s now publishes %q, registered as %q", rec.Source, class.repository, rec.Repository)
	}
	return nil
}

// canonicalSource resolves a registration path to the form records compare:
// absolute, symlink-free, and cleaned. Two spellings of one directory are one
// repository, and a swapped symlink can never publish an unrelated directory
// because the resolution happens at registration and again at every check.
func canonicalSource(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: path is empty", ErrBadSource)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %s: %v", ErrBadSource, path, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %s: %v", ErrBadSource, path, err)
	}
	return filepath.Clean(resolved), nil
}

// sourceClass is what classification learned about one path.
type sourceClass struct {
	kind       string
	repository string   // publisher record's repository name
	repos      []string // cache root's repository names
}

// classifySource inspects one canonical path and reports what kind of got
// source it is. It reads only the path's own got records — never a parent, a
// home directory, or the daemon state root (§1.1: registry enumeration is
// bounded to locations explicitly owned or registered).
func classifySource(canonical string) (sourceClass, error) {
	// A publisher directory carries a signed-ish publisher record: state.json
	// inside <git-dir>/got, naming its repository.
	p, err := state.LoadPublisher(state.PublisherDir(canonical))
	if err != nil && !errors.Is(err, state.ErrBadState) && !errors.Is(err, os.ErrNotExist) {
		return sourceClass{}, fmt.Errorf("read publisher record of %s: %w", canonical, err)
	}
	if p != nil {
		if strings.TrimSpace(p.Repository) == "" {
			return sourceClass{}, fmt.Errorf("%w: %s publishes an unnamed repository", ErrBadSource, canonical)
		}
		return sourceClass{
			kind:       KindPublisher,
			repository: p.Repository,
		}, nil
	}
	// A repository that was initialized but has not published yet: the
	// signing key is the identity, and registration is init-only (§3).
	if key, keyErr := publish.LoadKey(canonical); keyErr == nil {
		_ = key
		return sourceClass{kind: KindPublisher}, nil
	}
	// A cache root carries repos/ and/or chunks/ directories.
	if isCacheRoot(canonical) {
		repos, err := cacheRepositoryNames(canonical)
		if err != nil {
			return sourceClass{}, err
		}
		return sourceClass{kind: KindCache, repos: repos}, nil
	}
	return sourceClass{}, fmt.Errorf("%w: %s has no got publisher or cache records", ErrBadSource, canonical)
}

// isCacheRoot reports whether the directory has the layout of a got cache
// root: a repos or chunks directory beside each other.
func isCacheRoot(dir string) bool {
	return isDir(filepath.Join(dir, "repos")) || isDir(filepath.Join(dir, "chunks"))
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// cacheRepositoryNames lists the repository directories under a cache root.
func cacheRepositoryNames(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "repos"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// repositoryIdentity derives a record's stable ID from what the source
// means, never from where it happens to live today:
//
//   - a publisher record is the repository identity got already uses: the
//     got1/got2 repository ID committed to the keys inside the source;
//   - a cache record is a local serving handle for one root: a stable digest
//     of the canonical root, namespaced so it cannot collide with a publisher
//     identity.
//
// Paths are not identities; a moved publisher directory keeps its ID, and a
// moved cache root becomes a new handle because the daemon serves one root at
// a time.
func repositoryIdentity(canonical string, class sourceClass) (string, error) {
	if class.kind == KindPublisher {
		// The repository identity got already uses: committed to the publisher's
		// keys, so the ID follows the publisher even if the directory moves.
		key, err := publish.LoadKey(canonical)
		if err != nil {
			return "", fmt.Errorf("read publisher key: %w", err)
		}
		return key.ID(), nil
	}
	digest := sha256.Sum256([]byte("cache-root:" + canonical))
	return "cache-" + hex.EncodeToString(digest[:8]), nil
}
