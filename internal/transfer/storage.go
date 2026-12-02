// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package transfer

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// rootStorage routes every torrent the engine registers to the directory that
// owns its bytes (plan/daemon.md §4): a publisher repository is seeded in place
// from <git-dir>/got/data, a pulled artifact from the cache directory that
// already holds it, and anything the engine fetches itself lands in the
// engine's own data directory. One torrent client therefore serves several
// roots without duplicating a byte, because a got artifact is strictly a
// single-file v1 torrent whose data path is info.Name under the root.
//
// Per-root storage is got's own file storage (torrentx.DirStorage), so layout,
// files and piece completion are byte-for-byte what a direct-mode peer would
// write into that directory: plain final files, completion held in process
// memory and re-verified from the bytes on every open. Root storage instances
// are shared by every torrent bound to that root, which is the one directory
// per server the file storage assumes — and because completion lives in
// memory, seeding never contends with a live publisher over a state file in
// the data directory (plan/daemon.md §4).
type rootStorage struct {
	mu sync.Mutex
	// byHash maps an info-hash to the cleaned root that owns its bytes.
	byHash map[metainfo.Hash]string
	// byRoot holds one file-storage client per root, created on first use and
	// kept for every torrent bound to that root.
	byRoot map[string]storage.ClientImplCloser
}

func newRootStorage() *rootStorage {
	return &rootStorage{
		byHash: make(map[metainfo.Hash]string),
		byRoot: make(map[string]storage.ClientImplCloser),
	}
}

// cleanRoot resolves a root directory to the form storage bindings compare.
// The form is the canonical one: symlinks resolved, which on Windows also
// expands 8.3 short names. The daemon seeds from the registry's canonical
// source paths and quiesces with roots spelled the way they were configured
// — Go's TempDir is /var/... on macOS and C:\Users\RUNNER~1\... on Windows
// while the canonical forms are /private/var/... and C:\Users\runneradmin\...
// — and only the canonical form makes those the same root. A directory that
// no longer exists cannot be canonicalized, so its absolute spelling stands
// in: releasing the root of deleted bytes still works.
func cleanRoot(root string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("%w: root directory is empty", ErrBadRoot)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: resolve %s: %v", ErrBadRoot, root, err)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs), nil
}

// Bind registers the root that owns an info-hash's bytes. Seeding the same
// info-hash from a different directory would silently repoint where the daemon
// serves bytes from, so it is rejected: two repositories cannot collide on one
// content address without an explicit error.
func (s *rootStorage) Bind(hash metainfo.Hash, root string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.byHash[hash]; ok {
		if existing != root {
			return fmt.Errorf("%w: %s is seeded from %s, not %s",
				ErrRootConflict, hash.HexString(), existing, root)
		}
		return nil
	}
	s.byHash[hash] = root
	return nil
}

// BindOrFallback binds the fallback directory (the engine's own data
// directory) to an unbound info-hash and returns the root that now owns it,
// so a transfer the engine fetches itself always has storage to write into.
func (s *rootStorage) BindOrFallback(hash metainfo.Hash, fallback string) string {
	if cleaned, err := cleanRoot(fallback); err == nil {
		fallback = cleaned
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if root, ok := s.byHash[hash]; ok {
		return root
	}
	s.byHash[hash] = fallback
	return fallback
}

// Unbind forgets one binding. The root's storage stays: other torrents may
// share that directory, and piece completion is per directory.
func (s *rootStorage) Unbind(hash metainfo.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byHash, hash)
}

// ReleaseRoot closes and forgets the root's file storage once nothing is bound
// to it: a coordinated prune is about to delete or rewrite the directory's
// files (Windows refuses to remove open files), and a re-seed must verify
// against the new bytes rather than stale piece completion.
func (s *rootStorage) ReleaseRoot(root string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, bound := range s.byHash {
		if bound == root {
			return nil
		}
	}
	impl, ok := s.byRoot[root]
	if !ok {
		return nil
	}
	delete(s.byRoot, root)
	if err := impl.Close(); err != nil {
		return fmt.Errorf("close storage for %s: %w", root, err)
	}
	return nil
}

// OpenTorrent implements the library's storage.ClientImpl for the whole
// engine: it routes to the storage of the root bound to this info-hash.
func (s *rootStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, infoHash metainfo.Hash) (storage.TorrentImpl, error) {
	s.mu.Lock()
	root, ok := s.byHash[infoHash]
	var impl storage.ClientImplCloser
	if ok {
		impl = s.byRoot[root]
		if impl == nil {
			impl = torrentx.DirStorage(root)
			s.byRoot[root] = impl
		}
	}
	s.mu.Unlock()
	if !ok {
		return storage.TorrentImpl{}, fmt.Errorf("no storage bound for %s: seed it or fetch it through the engine first",
			infoHash.HexString())
	}
	return impl.OpenTorrent(ctx, info, infoHash)
}

// Close releases every per-root storage. The engine closes it last, after the
// torrent client has stopped asking for pieces.
func (s *rootStorage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var firstErr error
	for root, impl := range s.byRoot {
		if err := impl.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("close storage for %s: %w", root, err)
		}
	}
	s.byRoot = make(map[string]storage.ClientImplCloser)
	s.byHash = make(map[metainfo.Hash]string)
	return firstErr
}

// descriptorHash is the info-hash of validated metainfo bytes.
func descriptorHash(miBytes []byte) (metainfo.Hash, artifact.Info, error) {
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return metainfo.Hash{}, artifact.Info{}, err
	}
	var hash metainfo.Hash
	if err := hash.FromHexString(info.InfoHash); err != nil {
		return metainfo.Hash{}, artifact.Info{}, fmt.Errorf("%w: %v", artifact.ErrUnsafeMetainfo, err)
	}
	return hash, info, nil
}
