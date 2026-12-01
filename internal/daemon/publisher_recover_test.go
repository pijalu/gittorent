// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/gittest"
	"github.com/pijalu/gittorent/internal/state"
)

// fastForwardPack commits one more change in a client clone of the daemon's
// source and returns the old and new main OIDs with the client's pack.
func fastForwardPack(t *testing.T, gitDir string) (string, string, []byte) {
	t.Helper()
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))
	clientDir := filepath.Join(t.TempDir(), "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	pack := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))
	return oldOID, newOID, pack
}

// pushWithFinalizeFailure drives a full push whose finalize phase fails, so
// the session dies exactly past the commit point (§12.3).
func pushWithFinalizeFailure(t *testing.T, srv *server, repoID string, oldOID, newOID string, pack []byte) {
	t.Helper()
	srv.finalizeHook = func() error { return errors.New("crashed at finalize") }
	defer func() { srv.finalizeHook = nil }()
	stream := newFakeStream(context.Background(), []*gotdv1.ReceiveFrame{
		headerFrame(repoID, "crash-finalize"),
		dataFrame(commandSection([]string{oldOID + " " + newOID + " refs/heads/main"},
			"report-status side-band-64k atomic")),
		dataFrame(pack),
	})
	stream.eof = true
	if err := srv.ReceivePack(stream); err != nil {
		t.Fatalf("crashed session: %v", err)
	}
	if code := statusOf(t, stream).GetCode(); code == gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatal("push with a failing finalize reported success")
	}
}

// TestReceivePackPostCommitErrorKeepsRecord proves the post-commit contract:
// a failure after the commit point never rolls back — refs stay moved, the
// transaction record stays in the committing phase, and the quarantined
// objects stay in place for reconciliation (§12.3).
func TestReceivePackPostCommitErrorKeepsRecord(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	oldOID, newOID, pack := fastForwardPack(t, gitDir)
	worktree := filepath.Dir(gitDir)

	pushWithFinalizeFailure(t, srv, repoID, oldOID, newOID, pack)

	if got := refOID(t, worktree, "refs/heads/main"); got != newOID {
		t.Fatalf("ref after a post-commit failure = %s, want the committed %s", got, newOID)
	}
	rec, err := loadPushTransaction(srv.pushTxDir("crash-finalize"))
	if err != nil {
		t.Fatalf("load transaction record: %v", err)
	}
	if rec.Phase != pushPhaseCommitting {
		t.Fatalf("record phase = %q, want %q", rec.Phase, pushPhaseCommitting)
	}
	if rec.Quarantine == "" {
		t.Fatal("record carries no quarantine directory")
	}
	if _, err := os.Stat(rec.Quarantine); err != nil {
		t.Fatalf("quarantine vanished before reconciliation: %v", err)
	}
}

// TestReconcileCommittingFinishesPublication proves crash reconciliation of
// a committing record whose refs already moved: the restart finishes the
// publication (state, pointer, seeds) without re-applying or re-signing
// anything (§12.3).
func TestReconcileCommittingFinishesPublication(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")

	srv, err := newServer(root, WithCacheRoot(filepath.Join(root, "cache")))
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

	oldOID, newOID, pack := fastForwardPack(t, gitDir)
	pushWithFinalizeFailure(t, srv, repoID, oldOID, newOID, pack)
	_ = srv.engine.Close()

	// The restart: a fresh server over the same state reconciles the
	// interrupted push and then re-seeds the published result.
	srv2, err := newServer(root, WithCacheRoot(filepath.Join(root, "cache")))
	if err != nil {
		t.Fatalf("restart newServer: %v", err)
	}
	t.Cleanup(func() { _ = srv2.engine.Close() })
	if err := srv2.recoverState(); err != nil {
		t.Fatalf("recoverState: %v", err)
	}
	assertReconciledPublication(t, srv2, gitDir, repoID, newOID)
}

// assertReconciledPublication proves the recovered daemon: the committed
// record with locator, the quarantine gone, publisher state and pointer at
// the pushed sequence, and the full seed set live (§12.3).
func assertReconciledPublication(t *testing.T, srv *server, gitDir, repoID, newOID string) {
	t.Helper()
	rec, err := loadPushTransaction(srv.pushTxDir("crash-finalize"))
	if err != nil {
		t.Fatalf("load transaction record after recovery: %v", err)
	}
	if rec.Phase != pushPhaseCommitted {
		t.Fatalf("record phase after recovery = %q, want %q", rec.Phase, pushPhaseCommitted)
	}
	if rec.Locator == "" {
		t.Fatal("recovered record carries no locator")
	}
	if _, err := os.Stat(rec.Quarantine); !os.IsNotExist(err) {
		t.Fatalf("quarantine survived reconciliation: %v", err)
	}
	record, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if record.Sequence != 2 || record.Refs["refs/heads/main"] != newOID {
		t.Fatalf("recovered publisher state = seq %d refs %v, want seq 2 at %s",
			record.Sequence, record.Refs, newOID)
	}
	if _, err := os.Stat(filepath.Join(state.PublisherDir(gitDir), "pointer.json")); err != nil {
		t.Fatalf("pointer after recovery: %v", err)
	}
	srv.seedMu.Lock()
	seeded := len(srv.seeds[repoID])
	srv.seedMu.Unlock()
	if seeded != 4 {
		t.Fatalf("recovered seed count = %d, want 4 (two published artifacts joined)", seeded)
	}
}

// TestReconcilePreparedTransactionAborts proves a prepared record from a
// pre-commit crash unwinds completely: the record and its scratch go, and no
// ref ever moved (§12.3).
func TestReconcilePreparedTransactionAborts(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	txDir := srv.pushTxDir("prepared-crash")
	rec := &pushTransaction{
		Format:       pushTransactionFormat,
		Session:      "prepared-crash",
		RepositoryID: repoID,
		GitDir:       gitDir,
		StateDir:     state.PublisherDir(gitDir),
		Phase:        pushPhasePrepared,
		Expected:     map[string]string{"refs/heads/main": oldOID},
		Proposed:     map[string]string{"refs/heads/main": "2222222222222222222222222222222222222222"},
		Sequence:     2,
		Quarantine:   filepath.Join(txDir, "quarantine"),
		CreatedAt:    time.Now().Unix(),
		UpdatedAt:    time.Now().Unix(),
	}
	if err := srv.savePushTransaction(rec); err != nil {
		t.Fatalf("persist prepared record: %v", err)
	}
	if err := os.MkdirAll(rec.Quarantine, 0o700); err != nil {
		t.Fatalf("create quarantine: %v", err)
	}

	if err := srv.reconcilePushTransactions(); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if _, err := os.Stat(txDir); !os.IsNotExist(err) {
		t.Fatalf("prepared transaction survived recovery: %v", err)
	}
	if got := refOID(t, worktree, "refs/heads/main"); got != oldOID {
		t.Fatalf("ref moved to %s during recovery of an aborted push", got)
	}
}

// TestReconcileCommittingWithMovedRefsDegrades proves the mixed case: an
// interrupted push whose expected refs no longer match the repository marks
// the record and the registry degraded for the operator instead of guessing
// (§12.3).
func TestReconcileCommittingWithMovedRefsDegrades(t *testing.T) {
	srv, gitDir, repoID := preparePushServer(t)
	worktree := filepath.Dir(gitDir)
	oldOID := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "main"))

	txDir := srv.pushTxDir("moved-crash")
	rec := &pushTransaction{
		Format:       pushTransactionFormat,
		Session:      "moved-crash",
		RepositoryID: repoID,
		GitDir:       gitDir,
		StateDir:     state.PublisherDir(gitDir),
		Phase:        pushPhaseCommitting,
		Expected:     map[string]string{"refs/heads/main": "1111111111111111111111111111111111111111"},
		Proposed:     map[string]string{"refs/heads/main": "2222222222222222222222222222222222222222"},
		Sequence:     2,
		CreatedAt:    time.Now().Unix(),
		UpdatedAt:    time.Now().Unix(),
	}
	if err := srv.savePushTransaction(rec); err != nil {
		t.Fatalf("persist committing record: %v", err)
	}

	if err := srv.reconcilePushTransactions(); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got, ok := srv.reg.Get(repoID)
	if !ok {
		t.Fatalf("registry lost %s", repoID)
	}
	if !got.Degraded {
		t.Fatal("repository with a moved-ref interrupted push is not degraded")
	}
	after, err := loadPushTransaction(txDir)
	if err != nil {
		t.Fatalf("load record after recovery: %v", err)
	}
	if after.Phase != pushPhaseDegraded {
		t.Fatalf("record phase after recovery = %q, want %q", after.Phase, pushPhaseDegraded)
	}
	if got2 := refOID(t, worktree, "refs/heads/main"); got2 != oldOID {
		t.Fatalf("ref moved to %s during a degraded recovery", got2)
	}
}
