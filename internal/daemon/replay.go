// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
)

// The remote plane is reachable by untrusted networks, so every mutation it
// accepts carries two extra duties (§8, §9, §10): a replayed request with the
// same idempotency key must not execute twice, and `repo add PATH` must stay
// inside operator-configured source roots with no server paths in replies.

const (
	// remoteReplayCapacity bounds the replay cache; remoteReplayTTL retires
	// entries so keys cannot be replayed indefinitely after the fact.
	remoteReplayCapacity = 4096
	remoteReplayTTL      = 30 * time.Minute
)

// remoteMutationMethods are the unary RPCs that change daemon state: repeated
// submission with the same idempotency key must return the first result
// rather than publish, stop, or prune twice (§9).
var remoteMutationMethods = map[string]bool{
	"/gotd.v1.Daemon/AddRepository":    true,
	"/gotd.v1.Daemon/RemoveRepository": true,
	"/gotd.v1.Daemon/RescanRepository": true,
	"/gotd.v1.Daemon/Stop":             true,
	"/gotd.v1.Daemon/Prune":            true,
	"/gotd.v1.Daemon/PruneRoot":        true,
	"/gotd.v1.Daemon/Pull":             true,
	"/gotd.v1.Daemon/Publish":          true,
	"/gotd.v1.Daemon/CancelJob":        true,
}

// headered matches every generated gotd request: they all expose the shared
// RequestHeader through GetHeader.
type headered interface {
	GetHeader() *gotdv1.RequestHeader
}

type replayKey struct {
	user   string
	method string
	key    string
}

type replayEntry struct {
	resp any
	err  error
	last time.Time
	// seq is a monotonic touch sequence: the cache evicts the entry touched
	// longest ago, which a wall-clock timestamp alone cannot order when the
	// clock ties (fast machines reuse the same instant across operations).
	seq uint64
}

// replayCache remembers one response per (identity, method, idempotency key)
// so a replayed mutation returns the original result instead of executing
// again. It is bounded in entries and age; two concurrent first-time callers
// may both execute (best effort protection, not a transaction queue).
type replayCache struct {
	mu      sync.Mutex
	cap     int
	entries map[replayKey]*replayEntry
	now     func() time.Time
	seq     uint64
}

func newReplayCache(capacity int) *replayCache {
	return &replayCache{
		cap:     capacity,
		entries: make(map[replayKey]*replayEntry, capacity),
		now:     time.Now,
	}
}

func (c *replayCache) get(user, method, key string) (any, error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := replayKey{user, method, key}
	e, ok := c.entries[k]
	if !ok {
		return nil, nil, false
	}
	now := c.now()
	if now.Sub(e.last) > remoteReplayTTL {
		delete(c.entries, k)
		return nil, nil, false
	}
	c.seq++
	e.seq = c.seq
	e.last = now
	return e.resp, e.err, true
}

func (c *replayCache) put(user, method, key string, resp any, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= c.cap {
		c.sweepExpiredLocked(now)
	}
	for len(c.entries) >= c.cap {
		c.evictOldestLocked()
	}
	c.seq++
	c.entries[replayKey{user, method, key}] = &replayEntry{resp: resp, err: err, last: now, seq: c.seq}
}

func (c *replayCache) sweepExpiredLocked(now time.Time) {
	for k, e := range c.entries {
		if now.Sub(e.last) > remoteReplayTTL {
			delete(c.entries, k)
		}
	}
}

func (c *replayCache) evictOldestLocked() {
	var oldestKey replayKey
	var oldestSeq uint64
	first := true
	for k, e := range c.entries {
		if first || e.seq < oldestSeq {
			oldestKey, oldestSeq, first = k, e.seq, false
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}

// remoteReplayUnaryInterceptor caches mutation responses by idempotency key.
// It must sit behind the auth interceptor: entries are scoped to the
// authenticated identity, and never shared across users.
func remoteReplayUnaryInterceptor(cache *replayCache) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !remoteMutationMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		key := ""
		if h, ok := req.(headered); ok && h.GetHeader() != nil {
			key = h.GetHeader().GetIdempotencyKey()
		}
		if key == "" {
			return handler(ctx, req)
		}
		user, _ := ctx.Value(remoteUserKey{}).(remoteUser)
		if resp, err, hit := cache.get(user.name, info.FullMethod, key); hit {
			return resp, err
		}
		resp, err := handler(ctx, req)
		cache.put(user.name, info.FullMethod, key, resp, err)
		return resp, err
	}
}

// remoteSourceRootUnaryInterceptor restricts remote `repo add PATH` (§10): an
// administrator may register only paths inside the configured source roots,
// and with no roots configured no remote add is accepted at all.
func remoteSourceRootUnaryInterceptor(roots []string) grpc.UnaryServerInterceptor {
	allowed := resolveSourceRoots(roots)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if info.FullMethod != "/gotd.v1.Daemon/AddRepository" {
			return handler(ctx, req)
		}
		add, ok := req.(*gotdv1.AddRepositoryRequest)
		if !ok || !pathInSourceRoots(add.GetPath(), allowed) {
			return nil, status.Error(codes.PermissionDenied,
				"remote repository add is restricted to configured source roots")
		}
		return handler(ctx, req)
	}
}

// resolveSourceRoots normalizes the operator-configured roots to resolved
// absolute paths; missing or invalid roots are dropped (and thus deny more).
func resolveSourceRoots(roots []string) []string {
	if len(roots) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(roots))
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		abs = filepath.Clean(abs)
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	return out
}

// pathInSourceRoots reports whether path resolves strictly inside one of the
// configured roots. Symlinks are resolved so a link inside a root cannot
// smuggle in a target outside it. The root itself is not a source path.
func pathInSourceRoots(path string, roots []string) bool {
	if path == "" || len(roots) == 0 {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	} else {
		abs = resolveThroughExisting(abs)
	}
	abs = filepath.Clean(abs)
	for _, root := range roots {
		if abs == root {
			return false
		}
		if strings.HasPrefix(abs, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// resolveThroughExisting resolves symlinks along the deepest existing
// ancestor of a not-yet-existing path.
func resolveThroughExisting(path string) string {
	p := path
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			if p == path {
				return resolved
			}
			return filepath.Join(resolved, strings.TrimPrefix(path, p))
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		p = parent
	}
}

// remotePathScrubUnaryInterceptor keeps server-local filesystem paths out of
// replies to remote callers (§10): remote clients identify repositories by
// opaque ID/URI, not by probing host paths.
func remotePathScrubUnaryInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, resp any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if info.FullMethod == "/gotd.v1.Daemon/PruneRoot" {
			return nil, status.Error(codes.PermissionDenied, "PruneRoot is available only over local IPC")
		}
		r, err := handler(ctx, resp)
		switch out := r.(type) {
		case *gotdv1.RepositoryReply:
			if out.GetRepository() != nil {
				out.Repository.Source = ""
			}
		case *gotdv1.ListRepositoriesReply:
			for _, rec := range out.GetRepositories() {
				if rec != nil {
					rec.Source = ""
				}
			}
		case *gotdv1.PruneReply:
			out.RemovedPaths = nil
			out.Removals = nil
		}
		return r, err
	}
}
