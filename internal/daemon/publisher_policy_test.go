// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/pijalu/gittorent/internal/gitproto"
	"github.com/pijalu/gittorent/internal/gittest"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/state"
)

// fakePublisherStream is an in-memory Publisher_ReceivePackServer: the direct
// method-level tests drive push sessions without a network plane.
type fakePublisherStream struct {
	ctx    context.Context
	frames []*gotdv1.ReceiveFrame
	cursor int
	eof    bool // client closed its send side after the queued frames

	sent []*gotdv1.ReceiveEvent
}

func newFakeStream(ctx context.Context, frames []*gotdv1.ReceiveFrame) *fakePublisherStream {
	return &fakePublisherStream{ctx: ctx, frames: frames}
}

func (f *fakePublisherStream) Context() context.Context     { return f.ctx }
func (f *fakePublisherStream) SetHeader(metadata.MD) error  { return nil }
func (f *fakePublisherStream) SendHeader(metadata.MD) error { return nil }
func (f *fakePublisherStream) SetTrailer(metadata.MD)       {}

func (f *fakePublisherStream) Send(ev *gotdv1.ReceiveEvent) error {
	f.sent = append(f.sent, ev)
	return nil
}

func (f *fakePublisherStream) RecvMsg(any) error {
	return context.Canceled
}

func (f *fakePublisherStream) SendMsg(any) error { return nil }

func (f *fakePublisherStream) Recv() (*gotdv1.ReceiveFrame, error) {
	if f.cursor < len(f.frames) {
		frame := f.frames[f.cursor]
		f.cursor++
		return frame, nil
	}
	if f.eof {
		// The client closed its send side: the pack section's delimiter.
		return nil, io.EOF
	}
	// The client's send side stays open and silent; the session's idle
	// deadline or context governs the wait, like a real Recv.
	<-f.ctx.Done()
	return nil, f.ctx.Err()
}

// statusOf digs the terminal status out of the sent events.
func statusOf(t *testing.T, stream *fakePublisherStream) *gotdv1.ReceiveStatus {
	t.Helper()
	for _, ev := range stream.sent {
		if s := ev.GetStatus(); s != nil {
			return s
		}
	}
	t.Fatal("session sent no terminal status")
	return nil
}

// advertisementOf returns the first data event's bytes.
func advertisementOf(t *testing.T, stream *fakePublisherStream) []byte {
	t.Helper()
	for _, ev := range stream.sent {
		if d := ev.GetData(); d != nil {
			return d
		}
	}
	t.Fatal("session sent no advertisement data")
	return nil
}

// headerFrame builds the session-opening frame.
func headerFrame(repoID, key string) *gotdv1.ReceiveFrame {
	return &gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Header{Header: &gotdv1.ReceiveHeader{
		Header:       &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: key},
		RepositoryId: repoID,
	}}}
}

// dataFrame wraps raw protocol bytes.
func dataFrame(data []byte) *gotdv1.ReceiveFrame {
	return &gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Data{Data: data}}
}

// commandSection encodes the client's command lines with caps then flush.
func commandSection(cmds []string, caps string) []byte {
	var b strings.Builder
	for i, cmd := range cmds {
		if i == 0 {
			cmd += "\x00" + caps
		}
		b.WriteString(gitproto.Encode(cmd))
	}
	b.WriteString(gitproto.Flush())
	return []byte(b.String())
}

// preparePushServer registers a published repository on a method-level
// server (no network planes) and returns it with the git directory.
func preparePushServer(t *testing.T, opts ...ServeOption) (*server, string, string) {
	t.Helper()
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	srv, err := newServer(root, append([]ServeOption{WithCacheRoot(filepath.Join(root, "cache"))}, opts...)...)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.engine.Close() })
	reg, err := OpenRegistry(NewLayout(root).Registry)
	if err != nil {
		t.Fatalf("open registry: %v", err)
	}
	srv.reg = reg
	if _, err := srv.reg.AddPath(gitDir); err != nil {
		t.Fatalf("add repository: %v", err)
	}
	return srv, gitDir, repoID
}

// TestReceivePackRejectsNonFastForward proves the default policy refuses an
// update that would discard history, before any ref moves (§12.1, §12.4
// non-fast-forward).
func TestReceivePackRejectsNonFastForward(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	// A rebased client: an unrelated root commit, so oldOID is not an
	// ancestor of newOID and the update would discard the published history.
	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Git(t, clientDir, "checkout", "--orphan", "rebased")
	gittest.Commit(t, clientDir, "pushed.txt", "rebased\n", "unrelated root commit")
	newOID := gittest.Head(t, clientDir)
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "nonff"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		dataFrame(packBytes),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if err != nil {
		t.Fatalf("non-fast-forward push session: %v", err)
	}
	if code := statusOf(t, stream).GetCode(); code != gotdv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("non-fast-forward push outcome = %v, want PERMISSION_DENIED", code)
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s during a refused non-fast-forward push", got)
	}
}

// TestReceivePackRejectsDelete proves the default policy refuses ref
// deletion and never advertises the capability that would allow it (§12.1).
func TestReceivePackRejectsDelete(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	// The default advertisement must not offer delete-refs. A flush ends the
	// session cleanly after the advertisement ("no ref updates requested").
	advStream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "del-adv"),
		dataFrame([]byte(gitproto.Flush())),
	})
	if err := srv.ReceivePack(advStream); err != nil {
		t.Fatalf("advertisement session: %v", err)
	}
	if _, caps := advertisedRefs(t, advertisementOf(t, advStream)); strings.Contains(caps, "delete-refs") {
		t.Fatalf("default advertisement offers delete-refs: %q", caps)
	}

	zero := "0000000000000000000000000000000000000000"
	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "del"),
		dataFrame(commandSection([]string{oldOID + " " + zero + " refs/heads/main"},
			"report-status side-band-64k atomic")),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delete push error = %v, want PermissionDenied", err)
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("delete moved the ref to %s", got)
	}
}

// TestReceivePackRejectsHiddenRef proves refs outside the published
// namespaces are denied before any pack is read (§12.1 hidden refs).
func TestReceivePackRejectsHiddenRef(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	newOID := gittest.Head(t, worktree)
	zero := "0000000000000000000000000000000000000000"

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "hidden"),
		dataFrame(commandSection([]string{zero + " " + newOID + " refs/secret/config"},
			"report-status side-band-64k atomic")),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("hidden-ref push error = %v, want PermissionDenied", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "refs", "secret")); !os.IsNotExist(err) {
		t.Fatalf("hidden ref directory exists after refusal: %v", err)
	}
}

// TestReceivePackRejectsMissingObjects proves the connectivity refusal: a
// pack that quietly assumes objects the daemon does not have (here the
// client's intermediate commit) fails before any ref moves, even though the
// pack itself is intact (§12.4 missing objects).
func TestReceivePackRejectsMissingObjects(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "c1.txt", "c1\n", "first client commit")
	midOID := gittest.Head(t, clientDir)
	gittest.Commit(t, clientDir, "c2.txt", "c2\n", "second client commit")
	newOID := gittest.Head(t, clientDir)
	// The pack excludes the client's first commit: the daemon has neither it
	// nor its objects, so the proposed history cannot resolve there.
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", midOID}, filepath.Join(t.TempDir(), "push.pack"))

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "missing"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		dataFrame(packBytes),
	})
	stream.eof = true
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("missing-object session: %v", err)
	}
	if code := statusOf(t, stream).GetCode(); code == gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatal("push with missing objects was accepted")
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s although the pack missed objects", got)
	}
}

// TestReceivePackRejectsHostileRefName proves the ref-syntax refusal: path
// components and traversal shapes never reach the ref transaction (§12.4
// malicious ref names).
func TestReceivePackRejectsHostileRefName(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	oldOID := strings.TrimSpace(gittest.Git(t, filepath.Dir(gitDir), "rev-parse", "main"))

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "hostile"),
		dataFrame(commandSection([]string{oldOID + " " + oldOID + " refs/heads/../evil"},
			"report-status side-band-64k atomic")),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("hostile ref push error = %v, want PermissionDenied", err)
	}
	if !strings.Contains(status.Convert(err).Message(), "outside the published namespaces") {
		t.Fatalf("hostile ref error %v does not name the namespace rule", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "evil")); !os.IsNotExist(err) {
		t.Fatalf("escaped ref file exists after refusal: %v", err)
	}
}

// TestReceivePackRejectsUnknownRepository proves the enumeration guard: an
// unregistered repository id gets the same generic PermissionDenied as any
// other unwritable target, before any advertisement or pack byte (§12.4
// unauthorized repository).
func TestReceivePackUnknownRepositoryRefused(t *testing.T) {
	srv, _, _ := preparePushServer(t)
	unknown := "got1AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(unknown, "unknown"),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unknown repository push error = %v, want PermissionDenied", err)
	}
	if !strings.Contains(status.Convert(err).Message(), "not writable through receive-pack") {
		t.Fatalf("unknown repository error %v does not use the generic refusal", err)
	}
	if len(stream.sent) != 0 {
		t.Fatalf("unknown repository got %d advertisement events before refusal", len(stream.sent))
	}
}

// TestReceivePackRejectsMalformedCommand proves the command-syntax refusal:
// a bogus object id never reaches policy or Git (§12.4 malicious object
// names).
func TestReceivePackRejectsMalformedCommand(t *testing.T) {
	srv, _, repoID := preparePushServer(t)
	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "malformed"),
		dataFrame(commandSection([]string{"zzzz40digitsexactly000000000000000000000x new refs/heads/main"},
			"report-status side-band-64k atomic")),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed command error = %v, want InvalidArgument", err)
	}
}

// TestReceivePackRejectsCorruptPack proves Git's strict index-pack rejects a
// damaged pack before anything is committed (§12.4 corrupt pack).
func TestReceivePackRejectsCorruptPack(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))
	// Corrupt the middle of the pack.
	packBytes[len(packBytes)/2] ^= 0xff

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "corrupt"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		dataFrame(packBytes),
	})
	stream.eof = true
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("corrupt pack session: %v", err)
	}
	if code := statusOf(t, stream).GetCode(); code != gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("corrupt pack outcome = %v, want INVALID_ARGUMENT", code)
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s after a corrupt pack", got)
	}
}

// TestReceivePackRejectsOversizedPack proves the policy pack bound rejects
// data beyond the configured maximum before the commit point (§12.1 max
// pack size; §12.4 oversized pack).
func TestReceivePackRejectsOversizedPack(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t, WithPushPolicy(pushPolicy{MaxPackBytes: 1024}))
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	// Incompressible content: zlib would crush repetitive text below the
	// policy bound even for a large file.
	random := make([]byte, 64*1024)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("random content: %v", err)
	}
	gittest.Commit(t, clientDir, "pushed.bin", string(random), "second commit")
	newOID := gittest.Head(t, clientDir)
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))
	if int64(len(packBytes)) <= 1024 {
		t.Fatalf("test pack of %d bytes does not exceed the 1024 byte policy", len(packBytes))
	}

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "oversized"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		dataFrame(packBytes),
	})
	stream.eof = true
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("oversized pack session: %v", err)
	}
	if code := statusOf(t, stream).GetCode(); code != gotdv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		t.Fatalf("oversized pack outcome = %v, want RESOURCE_EXHAUSTED", code)
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s after an oversized pack", got)
	}
}

// TestReceivePackRejectsUnknownCapability proves negotiation enforces only
// known capabilities: an unknown required capability fails before pack
// acceptance (§12.2).
func TestReceivePackRejectsUnknownCapability(t *testing.T) {
	srv, _, repoID := preparePushServer(t)

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "unknown-cap"),
		dataFrame(commandSection([]string{
			"1111111111111111111111111111111111111111 2222222222222222222222222222222222222222 refs/heads/main",
		}, "report-status push-cert")),
	})
	stream.eof = true
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unknown capability error = %v, want InvalidArgument", err)
	}
}

// TestReceivePackSecondSessionToSameRepositoryRefused proves the bounded
// session count: while one session holds the repository, a second is
// refused with ResourceExhausted (§12.2 bounded sessions).
func TestReceivePackSecondSessionToSameRepositoryRefused(t *testing.T) {
	srv, _, repoID := preparePushServer(t)

	// First session: opened, advertisement sent, then it stalls forever:
	// its client neither sends commands nor closes its side.
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	first := newFakeStream(firstCtx, []*gotdv1.ReceiveFrame{headerFrame(repoID, "first")})
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ReceivePack(first) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(first.sent) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if len(first.sent) == 0 {
		t.Fatal("first session never advertised")
	}

	second := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{headerFrame(repoID, "second")})
	err := srv.ReceivePack(second)
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second session error = %v, want ResourceExhausted", err)
	}
	// Release the first session: the client goes away, the session ends and
	// its closePushSession defer frees the per-repository slot.
	cancelFirst()
	<-errCh
}

// TestReceivePackRemoteNonAdminRefused proves the daemon-user half of
// authorization: a remote (TLS) caller without the administrator flag may
// not receive-pack even for a registered repository (§12.1).
func TestReceivePackRemoteNonAdminRefused(t *testing.T) {
	srv, _, repoID := preparePushServer(t)
	ctx := context.WithValue(context.Background(), remoteUserKey{}, remoteUser{name: "client", admin: false})
	stream := newFakeStream(ctx, []*gotdv1.ReceiveFrame{headerFrame(repoID, "remote")})
	err := srv.ReceivePack(stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-admin remote push error = %v, want PermissionDenied", err)
	}
}

// TestReceivePackRemoteAdminAccepted proves the admin remote user passes
// session authorization (the full flow is covered by the fast-forward test).
func TestReceivePackRemoteAdminAccepted(t *testing.T) {
	srv, _, repoID := preparePushServer(t)
	ctx := context.WithValue(context.Background(), remoteUserKey{}, remoteUser{name: "operator", admin: true})
	stream := newFakeStream(ctx, []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "remote-admin"),
		dataFrame([]byte(gitproto.Flush())),
	})
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("admin remote session: %v", err)
	}
	if len(stream.sent) == 0 {
		t.Fatal("admin remote session got no advertisement")
	}
}

// TestReceivePackDisconnectMidPackAborts proves the pre-commit disconnect
// contract: when the client stops mid-pack, nothing is committed, the
// quarantine is cleaned up, and no transaction record survives (§12.2).
func TestReceivePackDisconnectMidPackAborts(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))

	ctx, cancel := context.WithCancel(context.Background())
	stream := newFakeStream(ctx, []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "disconnect"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		// A truncated pack, then the client goes away.
		dataFrame(packBytes[:len(packBytes)/3]),
	})
	cancel() // the client's side dies before the pack completes
	_ = srv.ReceivePack(stream)

	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s after a mid-pack disconnect", got)
	}
	txDir := NewLayout(srv.root).Transactions
	if entries, err := os.ReadDir(txDir); err == nil && len(entries) > 0 {
		// Only the lock file for the finished session may remain; no
		// transaction record may survive an aborted push.
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".lock") {
				continue
			}
			t.Fatalf("aborted push left %s in the transactions directory", e.Name())
		}
	}
}

// TestReceivePackRetryWithCommittedKeyReplays proves the idempotency
// contract: a retry that reuses a committed session's key gets the recorded
// outcome — same locator, report ok — and never re-applies the push (§12.2).
func TestReceivePackRetryWithCommittedKeyReplays(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	worktree := filepath.Dir(gitDir)
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	addSource(t, c, gitDir)
	awaitTorrents(t, c, 2)

	clientDir := filepath.Join(root, "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	oldOID := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main~1"))

	p := pushFromClient(t, c, repoID, clientDir, oldOID, newOID)
	requirePushAccepted(t, p, "refs/heads/main")
	firstLocator := p.status.GetLocator()

	// The retry: identical session key, identical commands. It must replay
	// the recorded outcome instead of executing again.
	stream, err := c.ReceivePack(context.Background())
	if err != nil {
		t.Fatalf("ReceivePack retry: %v", err)
	}
	q := newPushClient(t, stream)
	q.header(repoID) // the same "push-<repoID>" idempotency key
	q.commands([]string{oldOID + " " + newOID + " refs/heads/main"},
		"report-status side-band-64k atomic")
	q.drain()
	q.parseReport()
	requirePushAccepted(t, q, "refs/heads/main")
	if q.status.GetLocator() != firstLocator {
		t.Fatalf("retry locator = %q, want the recorded %q", q.status.GetLocator(), firstLocator)
	}
	record, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if record.Sequence != 2 {
		t.Fatalf("publisher sequence = %d after a replayed push, want 2 (no re-apply)", record.Sequence)
	}
}

// TestReceivePackUpdatesPublisherStateOnMultiRefAtomicPush proves a two-ref
// atomic push commits both refs together, publishes one sequence covering
// both, and leaves the source exactly at the proposed values (§12.4
// multi-ref atomic push).
func TestReceivePackUpdatesPublisherStateOnMultiRefAtomicPush(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed\n", "second commit")
	gittest.Git(t, clientDir, "branch", "feature/pushed", "main")
	newOID := gittest.Head(t, clientDir)
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))

	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "multi"),
		dataFrame(commandSection([]string{
			oldOID + " " + newOID + " refs/heads/main",
			"0000000000000000000000000000000000000000 " + newOID + " refs/heads/feature/pushed",
		}, "report-status side-band-64k atomic")),
		dataFrame(packBytes),
	})
	stream.eof = true
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("multi-ref atomic push: %v", err)
	}
	record, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if record.Sequence != 2 {
		t.Fatalf("publisher sequence = %d, want 2", record.Sequence)
	}
	if record.Refs["refs/heads/main"] != newOID || record.Refs["refs/heads/feature/pushed"] != newOID {
		t.Fatalf("publisher refs = %v, want both refs at %s", record.Refs, newOID)
	}
}

// refOID reads one ref from a repository.
func refOID(t *testing.T, dir, ref string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", ref))
}
