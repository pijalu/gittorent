// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

func TestReplayCacheRoundTrip(t *testing.T) {
	c := newReplayCache(8)
	wantErr := errors.New("boom")
	c.put("admin", "/gotd.v1.Daemon/AddRepository", "k1", "resp", wantErr)

	resp, err, hit := c.get("admin", "/gotd.v1.Daemon/AddRepository", "k1")
	if !hit {
		t.Fatal("cached key reported a miss")
	}
	if resp != "resp" || !errors.Is(err, wantErr) {
		t.Fatalf("cached entry corrupted: %v %v", resp, err)
	}
	// A replay must stay stable: repeated hits return the same entry.
	if _, _, hit := c.get("admin", "/gotd.v1.Daemon/AddRepository", "k1"); !hit {
		t.Fatal("second get missed")
	}
	if _, _, hit := c.get("admin", "/gotd.v1.Daemon/AddRepository", "other"); hit {
		t.Fatal("unknown key reported a hit")
	}
}

func TestReplayCacheScopesKeys(t *testing.T) {
	c := newReplayCache(8)
	c.put("admin", "/gotd.v1.Daemon/Prune", "shared", "a", nil)

	// The same key from a different identity or method must not resolve to
	// another caller's cached response.
	if _, _, hit := c.get("client", "/gotd.v1.Daemon/Prune", "shared"); hit {
		t.Fatal("key leaked across users")
	}
	if _, _, hit := c.get("admin", "/gotd.v1.Daemon/Stop", "shared"); hit {
		t.Fatal("key leaked across methods")
	}
}

func TestReplayCacheBounded(t *testing.T) {
	c := newReplayCache(3)
	c.put("u", "m", "k1", 1, nil)
	c.put("u", "m", "k2", 2, nil)
	c.put("u", "m", "k3", 3, nil)
	// Refreshing k1 makes k2 the least recently used entry.
	if _, _, hit := c.get("u", "m", "k1"); !hit {
		t.Fatal("fresh entry missed")
	}
	c.put("u", "m", "k4", 4, nil)
	if len(c.entries) != 3 {
		t.Fatalf("cache grew to %d entries, want bounded 3", len(c.entries))
	}
	if _, _, hit := c.get("u", "m", "k2"); hit {
		t.Fatal("least recently used entry survived eviction")
	}
	for _, k := range []string{"k1", "k3", "k4"} {
		if _, _, hit := c.get("u", "m", k); !hit {
			t.Fatalf("entry %s evicted early", k)
		}
	}
}

// TestReplayCacheEvictsLeastRecentlyTouched pins the clock so every entry
// carries the same timestamp: eviction must then follow true LRU order by
// insertion/touch sequence, not map iteration luck.
func TestReplayCacheEvictsLeastRecentlyTouched(t *testing.T) {
	c := newReplayCache(3)
	c.now = func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) }
	c.put("u", "m", "k1", 1, nil)
	c.put("u", "m", "k2", 2, nil)
	c.put("u", "m", "k3", 3, nil)
	if _, _, hit := c.get("u", "m", "k1"); !hit {
		t.Fatal("fresh entry missed")
	}
	c.put("u", "m", "k4", 4, nil)
	if len(c.entries) != 3 {
		t.Fatalf("cache grew to %d entries, want bounded 3", len(c.entries))
	}
	if _, _, hit := c.get("u", "m", "k2"); hit {
		t.Fatal("least recently touched entry survived eviction")
	}
	for _, k := range []string{"k1", "k3", "k4"} {
		if _, _, hit := c.get("u", "m", k); !hit {
			t.Fatalf("entry %s evicted early", k)
		}
	}
}

func TestReplayCacheExpiry(t *testing.T) {
	now := time.Now()
	c := newReplayCache(8)
	fake := now
	c.now = func() time.Time { return fake }
	c.put("u", "m", "k1", 1, nil)
	if _, _, hit := c.get("u", "m", "k1"); !hit {
		t.Fatal("live entry missed")
	}
	fake = now.Add(remoteReplayTTL + time.Minute)
	if _, _, hit := c.get("u", "m", "k1"); hit {
		t.Fatal("expired entry still served")
	}
	if len(c.entries) != 0 {
		t.Fatalf("expired entry retained: %d", len(c.entries))
	}
}

// mutationCounter is a minimal unary handler that counts executions and
// returns a marker response, so tests can observe whether a request re-ran.
type mutationCounter struct {
	mu    sync.Mutex
	calls int
	resp  any
}

func (m *mutationCounter) handler(context.Context, any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return m.resp, nil
}

func (m *mutationCounter) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// idempotentProbe is a minimal stand-in for a generated request: it carries
// the shared header with one idempotency key.
type idempotentProbe struct {
	key string
}

func (p *idempotentProbe) GetHeader() *gotdv1.RequestHeader {
	return &gotdv1.RequestHeader{IdempotencyKey: p.key}
}

func replayRequest(key string) *idempotentProbe {
	return &idempotentProbe{key: key}
}

func addRepositoryRequest(path string) *gotdv1.AddRepositoryRequest {
	return &gotdv1.AddRepositoryRequest{
		Header: &gotdv1.RequestHeader{Protocol: ProtocolVersion},
		Path:   path,
	}
}

func TestRemoteReplayInterceptorReplaysMutations(t *testing.T) {
	cache := newReplayCache(16)
	ic := remoteReplayUnaryInterceptor(cache)
	counter := &mutationCounter{resp: "done"}
	info := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/Prune"}

	ctx := peerToContext(context.Background(), &mockPeer{addr: "10.0.0.1:1"})
	ctx = remoteMetadataContext(ctx, basicAuth("admin", "admin-pw"))
	// Replay sits behind the auth interceptor in production; emulate the
	// identity it would have attached.
	ctx = context.WithValue(ctx, remoteUserKey{}, remoteUser{name: "admin", admin: true})

	first, err := ic(ctx, replayRequest("job-1"), info, counter.handler)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	second, err := ic(ctx, replayRequest("job-1"), info, counter.handler)
	if err != nil {
		t.Fatalf("replayed call: %v", err)
	}
	if first != second {
		t.Fatal("replay returned a different response")
	}
	if counter.count() != 1 {
		t.Fatalf("mutation executed %d times, want exactly 1", counter.count())
	}

	// A different key is a fresh mutation, not a replay.
	if _, err := ic(ctx, replayRequest("job-2"), info, counter.handler); err != nil {
		t.Fatalf("fresh key: %v", err)
	}
	if counter.count() != 2 {
		t.Fatalf("fresh key did not execute: %d", counter.count())
	}
}

func TestRemoteReplayInterceptorIgnoresReadsAndEmptyKeys(t *testing.T) {
	cache := newReplayCache(16)
	ic := remoteReplayUnaryInterceptor(cache)
	counter := &mutationCounter{resp: "done"}

	ctx := context.WithValue(context.Background(), remoteUserKey{}, remoteUser{name: "admin", admin: true})

	// Reads and empty keys must never be cached: every call executes.
	readInfo := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/Health"}
	for i := 0; i < 3; i++ {
		if _, err := ic(ctx, replayRequest("same"), readInfo, counter.handler); err != nil {
			t.Fatalf("read call: %v", err)
		}
	}
	emptyInfo := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/Prune"}
	for i := 0; i < 2; i++ {
		if _, err := ic(ctx, replayRequest(""), emptyInfo, counter.handler); err != nil {
			t.Fatalf("empty key call: %v", err)
		}
	}
	if counter.count() != 5 {
		t.Fatalf("uncached calls executed %d times, want 5", counter.count())
	}
	if len(cache.entries) != 0 {
		t.Fatalf("reads/empty keys cached: %d entries", len(cache.entries))
	}
}

func TestRemoteReplayInterceptorPreservesErrors(t *testing.T) {
	cache := newReplayCache(16)
	ic := remoteReplayUnaryInterceptor(cache)
	wantErr := errors.New("registry closed")
	handler := func(context.Context, any) (any, error) { return nil, wantErr }
	info := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/Stop"}
	ctx := context.WithValue(context.Background(), remoteUserKey{}, remoteUser{name: "admin", admin: true})

	if _, first := ic(ctx, replayRequest("k"), info, handler); !errors.Is(first, wantErr) {
		t.Fatalf("first call: %v", first)
	}
	_, again := ic(ctx, replayRequest("k"), info, handler)
	if !errors.Is(again, wantErr) {
		t.Fatalf("replay changed the stored error: %v", again)
	}
}

func TestRemoteSourceRootInterceptor(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")

	counter := &mutationCounter{resp: "added"}
	ic := remoteSourceRootUnaryInterceptor([]string{inside})
	info := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/AddRepository"}
	ctx := context.Background()

	if _, err := ic(ctx, addRepositoryRequest(filepath.Join(inside, "repo.git")), info, counter.handler); err != nil {
		t.Fatalf("path inside the source root refused: %v", err)
	}
	if counter.count() != 1 {
		t.Fatal("allowed path did not reach the handler")
	}
	_, err := ic(ctx, addRepositoryRequest(outside), info, counter.handler)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("path outside source roots: %v, want PermissionDenied", err)
	}
	if counter.count() != 1 {
		t.Fatal("refused path still executed")
	}
	// Non-add methods pass through untouched: the restriction is only for
	// remote `repo add PATH`.
	other := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/Status"}
	if _, err := ic(ctx, replayRequest("x"), other, counter.handler); err != nil {
		t.Fatalf("unrelated method refused: %v", err)
	}
}

func TestRemoteSourceRootInterceptorDeniesByDefault(t *testing.T) {
	counter := &mutationCounter{resp: "added"}
	ic := remoteSourceRootUnaryInterceptor(nil) // no roots configured
	info := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/AddRepository"}

	_, err := ic(context.Background(), addRepositoryRequest(t.TempDir()), info, counter.handler)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("add without configured roots: %v, want PermissionDenied", err)
	}
	if counter.count() != 0 {
		t.Fatal("denied add still executed")
	}
}

func TestRemoteSourceRootInterceptorSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	// A symlink inside the root pointing outside must not pass the check.
	escape := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(escape, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(inside, "jump")
	if err := os.Symlink(escape, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	ic := remoteSourceRootUnaryInterceptor([]string{inside})
	info := &grpc.UnaryServerInfo{FullMethod: "/gotd.v1.Daemon/AddRepository"}
	if _, err := ic(context.Background(), addRepositoryRequest(link), info, func(context.Context, any) (any, error) {
		return nil, nil
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("symlink escape accepted: %v, want PermissionDenied", err)
	}
}
