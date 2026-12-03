// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/publish"
)

// Interrupted pushes are reconciled deterministically at startup (§12.3): a
// prepared record is pre-commit, so it unwinds; a committing or committed
// record is at or past the commit point, so recovery finishes the
// publication — re-applying the ref transaction only when the refs still
// match the record's expected values, never guessing on a moved repository.

// loadPushTransaction reads one transaction record from its session
// directory.
func loadPushTransaction(txDir string) (*pushTransaction, error) {
	data, err := os.ReadFile(filepath.Join(txDir, "transaction.json"))
	if err != nil {
		return nil, err
	}
	var rec pushTransaction
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("transaction record: %w", err)
	}
	if rec.Format != pushTransactionFormat {
		return nil, fmt.Errorf("transaction record format %d, want %d", rec.Format, pushTransactionFormat)
	}
	return &rec, nil
}

// reconcilePushTransactions sweeps the transactions directory at startup and
// resolves every interrupted push record. One irreconcilable record degrades
// its repository; it never fails the daemon, because one bad push must not
// take down every other seed.
func (s *server) reconcilePushTransactions() error {
	txRoot := NewLayout(s.root).Transactions
	entries, err := os.ReadDir(txRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read transactions: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		s.reconcilePushTransaction(filepath.Join(txRoot, entry.Name()))
	}
	return nil
}

// reconcilePushTransaction resolves one interrupted push record.
func (s *server) reconcilePushTransaction(txDir string) {
	rec, err := loadPushTransaction(txDir)
	if err != nil {
		// An unreadable record cannot be reconciled mechanically: it stays
		// on disk for the operator.
		return
	}
	if rec.Phase != pushPhasePrepared && rec.Phase != pushPhaseCommitting && rec.Phase != pushPhaseCommitted {
		return // degraded records wait for the operator
	}
	lockPath := pushLockFile(s.root, rec.RepositoryID)
	// A restart proves the previous lock holder is gone; reclaim outright.
	_ = os.Remove(lockPath)
	release, err := acquirePushLock(lockPath)
	if err != nil {
		return // a live push owns the repository; it finishes its own record
	}
	defer release()
	if rec.Phase == pushPhasePrepared {
		// Pre-commit crash: nothing observable happened. Post-restart there
		// are no seeds to unwind — they were in-memory only.
		_ = os.Remove(filepath.Join(txDir, "transaction.json"))
		_ = os.RemoveAll(txDir)
		return
	}
	s.finishInterruptedPush(rec, txDir)
}

// finishInterruptedPush completes a committing or committed record: the refs
// are either already at the proposed values (finish the publication), still
// at the expected values (re-apply the commit), or neither (degrade for the
// operator).
func (s *server) finishInterruptedPush(rec *pushTransaction, txDir string) {
	runner, err := gitengine.Open(context.Background())
	if err != nil {
		s.degradePushRecord(rec, fmt.Errorf("git: %w", err))
		return
	}
	current, err := currentRefsEnv(runner, rec.GitDir, gitengine.ExecEnv())
	if err != nil {
		s.degradePushRecord(rec, fmt.Errorf("read refs: %w", err))
		return
	}
	switch {
	case refsMatch(current, rec.Proposed):
		// The commit point passed; only the publication may be missing.
	case refsMatchExpected(current, rec.Expected):
		if !s.reapplyInterruptedCommit(rec, runner) {
			return
		}
	default:
		s.degradePushRecord(rec, errors.New("repository refs moved during an interrupted push"))
		return
	}
	if err := s.finalizeInterruptedPush(rec); err != nil {
		s.degradePushRecord(rec, err)
		return
	}
	rec.Phase = pushPhaseCommitted
	rec.UpdatedAt = nowUnix()
	_ = s.savePushTransaction(rec)
	// The committed record stays for retry attachment; the scratch goes.
	_ = os.RemoveAll(filepath.Join(txDir, "candidate"))
	if rec.Quarantine != "" {
		_ = os.RemoveAll(rec.Quarantine)
	}
}

// reapplyInterruptedCommit finishes the commit for a record that crashed
// between the phase persist and the ref transaction: leftover quarantined
// objects migrate, then the refs move in one atomic transaction. It reports
// whether recovery may continue.
func (s *server) reapplyInterruptedCommit(rec *pushTransaction, runner *gitengine.Engine) bool {
	if rec.Quarantine != "" {
		if _, err := os.Stat(rec.Quarantine); err == nil {
			if err := migrateQuarantine(rec.Quarantine, filepath.Join(rec.GitDir, "objects")); err != nil {
				s.degradePushRecord(rec, fmt.Errorf("migrate quarantined objects: %w", err))
				return false
			}
		}
	}
	if err := atomicRefUpdate(runner, rec.GitDir, rec.Proposed, rec.Expected); err != nil {
		s.degradePushRecord(rec, fmt.Errorf("ref transaction: %w", err))
		return false
	}
	return true
}

// finalizeInterruptedPush rehydrates the publication input from the record —
// re-deriving and re-signing nothing (§12.3) — and writes the publisher
// state and pointer. Idempotent: a crash after the pointer writes simply
// writes the same bytes again.
func (s *server) finalizeInterruptedPush(rec *pushTransaction) error {
	chunks := make([]artifact.Descriptor, 0, len(rec.Artifacts))
	for _, a := range rec.Artifacts {
		chunks = append(chunks, a.descriptor())
	}
	snapshot := rec.Snapshot.descriptor()
	for _, desc := range append(append([]artifact.Descriptor(nil), chunks...), snapshot) {
		if !publish.StagedBytesPresent(desc) {
			return fmt.Errorf("staged artifact %s is missing from %s", desc.Name, rec.StateDir)
		}
	}
	key, err := publish.LoadKey(rec.GitDir)
	if err != nil {
		return fmt.Errorf("load signing key: %w", err)
	}
	if key.ID() != rec.RepositoryID {
		return fmt.Errorf("signing key is %s, recorded repository is %s", key.ID(), rec.RepositoryID)
	}
	pointerFile := recordedPointerPath(rec.StateDir)
	input := publish.FinalizeInput{
		Sequence:         rec.Sequence,
		Digest:           rec.Digest,
		HeadRef:          rec.HeadRef,
		HeadOID:          rec.HeadOID,
		Refs:             rec.Proposed,
		Chunks:           chunks,
		SnapshotArtifact: snapshot,
		Trackers:         s.trackers,
	}
	if err := publish.FinalizeRecorded(key, rec.StateDir, pointerFile, s.engine.Addrs(), input); err != nil {
		return fmt.Errorf("publish committed snapshot: %w", err)
	}
	link, err := magnet.New(rec.Snapshot.InfoHash, rec.Snapshot.Name, rec.Snapshot.Size, s.engine.Addrs(), s.flatTrackers())
	if err != nil {
		return fmt.Errorf("build locator: %w", err)
	}
	rec.Locator = link.String()
	return nil
}

// degradePushRecord freezes an irreconcilable record and marks its
// repository degraded: receive-pack refuses it until an operator intervenes.
func (s *server) degradePushRecord(rec *pushTransaction, cause error) {
	rec.Phase = pushPhaseDegraded
	rec.LastError = cause.Error()
	rec.UpdatedAt = nowUnix()
	_ = s.savePushTransaction(rec)
	_ = s.reg.MarkResult(rec.RepositoryID,
		fmt.Errorf("interrupted push %s needs operator recovery: %v", rec.Session, cause))
}

// refsMatch reports whether every proposed ref sits exactly at its recorded
// value. Proposed never holds empty OIDs, so every entry must exist.
func refsMatch(current map[string]string, proposed map[string]string) bool {
	if len(proposed) == 0 {
		return false
	}
	for ref, oid := range proposed {
		if current[ref] != oid {
			return false
		}
	}
	return true
}

// refsMatchExpected reports whether the repository is exactly where the
// record expected it: untouched refs still at their old values, creates
// still absent.
func refsMatchExpected(current map[string]string, expected map[string]string) bool {
	for ref, old := range expected {
		now, exists := current[ref]
		if old == "" {
			if exists {
				return false
			}
			continue
		}
		if !exists || now != old {
			return false
		}
	}
	return true
}

// nowUnix is the record timestamp hook.
func nowUnix() int64 { return time.Now().Unix() }
