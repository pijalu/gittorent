// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitengine"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// pushWork carries one session through the pack phases (§12.3 steps 2–7).
type pushWork struct {
	sess      *pushSession
	stream    gotdv1.Publisher_ReceivePackServer
	runner    *gitengine.Engine
	key       *identity.Key
	txDir     string
	lockPath  string
	candidate *publish.PreparedCandidate
	seeded    [][]byte
	record    *pushTransaction
}

// pushTransaction is the durable record (§12.3 steps 4–6) in one JSON file.
// The phase order prepared → committing → committed is the crash boundary:
// before committing a crash aborts; after it, recovery finishes the exact
// frozen publication.
type pushTransaction struct {
	Format       int               `json:"format"`
	Session      string            `json:"session"`
	RepositoryID string            `json:"repositoryId"`
	GitDir       string            `json:"gitDir"`
	StateDir     string            `json:"stateDir"`
	Phase        string            `json:"phase"`
	Expected     map[string]string `json:"expected"`
	Proposed     map[string]string `json:"proposed"`
	Sequence     int64             `json:"sequence"`
	Digest       string            `json:"digest"`
	HeadRef      string            `json:"headRef"`
	HeadOID      string            `json:"headOid"`
	Locator      string            `json:"locator,omitempty"`
	Artifacts    []artifactRecord  `json:"artifacts"`
	Snapshot     artifactRecord    `json:"snapshot"`
	Quarantine   string            `json:"quarantine"`
	CreatedAt    int64             `json:"createdAt"`
	UpdatedAt    int64             `json:"updatedAt"`
	LastError    string            `json:"lastError,omitempty"`
}

// artifactRecord is one artifact identity in a transaction record. Metainfo
// lives beside the staged data file and is re-read by recovery.
type artifactRecord struct {
	InfoHash string `json:"infoHash"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Name     string `json:"name"`
	Path     string `json:"path"`
}

// descriptor rebuilds the artifact identity for the publish pipeline.
func (a artifactRecord) descriptor() artifact.Descriptor {
	return artifact.Descriptor{
		Name:     a.Name,
		Path:     a.Path,
		SHA256:   a.SHA256,
		Size:     a.Size,
		InfoHash: a.InfoHash,
	}
}

const pushTransactionFormat = 1

// push phases.
const (
	pushPhasePrepared   = "prepared"
	pushPhaseCommitting = "committing"
	pushPhaseCommitted  = "committed"
	pushPhaseDegraded   = "degraded"
)

// runPushPhases drives one accepted push through quarantine, validation,
// the prepared candidate, the atomic commit, and the publication.
func (s *server) runPushPhases(ctx context.Context, work *pushWork) (string, error) {
	sess := work.sess
	if err := sess.receivePackData(work); err != nil {
		return "", err
	}
	if err := s.beginPushTransaction(work); err != nil {
		return "", err
	}
	locator, err := s.commitPush(ctx, work)
	if err != nil {
		// Before the commit point the push unwinds completely. Past it, the
		// record owns the outcome: refs may already be moved, so nothing rolls
		// back and reconciliation finishes the publication (§12.3) — in this
		// session's wake or on the next start.
		if work.record == nil || work.record.Phase == pushPhasePrepared {
			s.abortPush(work, err)
		}
		return "", err
	}
	s.finishPush(work, locator)
	return locator, nil
}

// receivePackData reads the raw pack bytes: everything after the command
// section's flush is pack data, exactly as Git's protocol delimits it — the
// section ends when the client closes its send side (§12.2). A delete-only
// push sends no pack. Bytes already buffered behind the command flush count
// first, because send-pack pipelines the pack behind the commands.
func (sess *pushSession) receivePackData(work *pushWork) error {
	// Whatever the decoder buffered beyond the command flush is the pack's
	// head; the decoder's pkt-line duty ends here.
	pack := append([]byte(nil), sess.decoder.Rest()...)
	if !needPackFor(sess.commands) {
		if len(pack) != 0 {
			return status.Errorf(codes.InvalidArgument, "delete-only pushes carry no pack")
		}
		return nil
	}
	quarantine, err := makeQuarantine(work.txDir)
	if err != nil {
		return err
	}
	sess.quarantine = quarantine
	pack, err = sess.readPackFrames(work.stream.Context(), work, pack)
	if err != nil {
		return err
	}
	if len(pack) == 0 {
		return status.Errorf(codes.InvalidArgument, "no pack data arrived for a ref update")
	}
	if err := sess.indexQuarantinePack(work, pack); err != nil {
		return err
	}
	return sess.checkProposedUpdates(work)
}

// needPackFor reports whether any command carries objects: delete-only
// pushes send no pack.
func needPackFor(cmds []pushCommand) bool {
	for _, cmd := range cmds {
		if !cmd.isDelete() {
			return true
		}
	}
	return false
}

// makeQuarantine creates the push's quarantine object directory (§12.3
// step 3): index-pack installs the pack there before it is trusted.
func makeQuarantine(txDir string) (string, error) {
	quarantine := filepath.Join(txDir, "quarantine")
	for _, dir := range []string{
		filepath.Join(quarantine, "pack"),
		filepath.Join(quarantine, "info"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", status.Errorf(codes.Internal, "create quarantine: %v", err)
		}
	}
	return quarantine, nil
}

// readPackFrames appends the raw pack frames to head until the client closes
// its send side, enforcing the policy pack bound and the session byte bound
// (§12.1, §12.2).
func (sess *pushSession) readPackFrames(ctx context.Context, work *pushWork, head []byte) ([]byte, error) {
	packLimit := sess.policy.MaxPackBytes
	pack := head
	for {
		frame, err := recvPackFrame(ctx, work.stream)
		if err != nil {
			return nil, err
		}
		if frame == nil {
			return pack, nil // the client closed its side: the pack is complete
		}
		data := frame.GetData()
		sess.totalBytes += int64(len(data))
		sess.packBytes += int64(len(data))
		if sess.packBytes > packLimit {
			return nil, status.Errorf(codes.ResourceExhausted, "pack of %d bytes exceeds the %d byte policy limit",
				sess.packBytes, packLimit)
		}
		if sess.totalBytes > maxPushTotalBytes {
			return nil, status.Errorf(codes.ResourceExhausted, "push exceeds the %d byte session limit", maxPushTotalBytes)
		}
		pack = append(pack, data...)
	}
}

// indexQuarantinePack installs the pack into the quarantine object directory
// with Git's own strict checks: --strict fsck-checks every object, --fix-thin
// completes a thin pack against the live object database, and the quarantine
// environment keeps every read scoped to this push (§12.3 step 3).
func (sess *pushSession) indexQuarantinePack(work *pushWork, pack []byte) error {
	git, err := gitBinary(work.runner)
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "%v", err)
	}
	env := append(gitengine.ExecEnv(),
		"GIT_OBJECT_DIRECTORY="+sess.quarantine,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(sess.gitDir, "objects"),
	)
	cmd := exec.Command(git, "index-pack", "--strict", "--fix-thin", "--stdin")
	cmd.Dir = sess.gitDir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(string(pack))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "git rejected the pack: %s", firstLine(string(out)))
	}
	return nil
}

// checkProposedUpdates runs the policy and reachability checks that need the
// quarantined objects: every proposed ref must resolve, stay reachable, and
// keep fast-forward semantics (§12.3 steps 1 and 3).
func (sess *pushSession) checkProposedUpdates(work *pushWork) error {
	env := quarantineEnv(sess)
	current, err := currentRefsEnv(work.runner, sess.gitDir, env)
	if err != nil {
		return status.Errorf(codes.Internal, "read refs: %v", err)
	}
	for _, cmd := range sess.commands {
		if cmd.isDelete() {
			continue
		}
		if err := sess.checkProposedUpdate(work, env, cmd, current); err != nil {
			return err
		}
	}
	return nil
}

// checkProposedUpdate proves one proposed update against the quarantined
// objects: the new value must resolve inside the pushed history, a non-create
// update must stay fast-forward unless policy allows otherwise, and the old
// OID must still be current (§12.3 step 3).
func (sess *pushSession) checkProposedUpdate(work *pushWork, env []string, cmd pushCommand, current map[string]string) error {
	if err := sess.resolvesInPush(work, env, cmd, current); err != nil {
		return err
	}
	if !cmd.isCreate() && !sess.policy.AllowNonFastForward {
		ancestor, err := isAncestorEnv(work.runner, sess.gitDir, env, cmd.Old, cmd.New)
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "cannot check fast-forward for %s: %s", cmd.Ref, firstLine(err.Error()))
		}
		if !ancestor {
			return status.Errorf(codes.PermissionDenied,
				"updating %s would discard history (non-fast-forward), which policy denies", cmd.Ref)
		}
	}
	if now, exists := current[cmd.Ref]; exists && now != cmd.Old {
		return status.Errorf(codes.InvalidArgument, "stale ref info for %s: advertised %s, sent %s; fetch first",
			cmd.Ref, now, cmd.Old)
	}
	return nil
}

// resolvesInPush walks the proposed commit through the quarantine plus live
// objects; a missing object fails here (§12.3 step 3).
func (sess *pushSession) resolvesInPush(work *pushWork, env []string, cmd pushCommand, current map[string]string) error {
	args := []string{"rev-list", "--objects", "--quiet", cmd.New, "--not"}
	for _, oid := range current {
		args = append(args, oid)
	}
	if out, err := runGitEnv(work.runner, sess.gitDir, env, args...); err != nil {
		return status.Errorf(codes.InvalidArgument, "ref %s does not resolve inside the pushed history: %s",
			cmd.Ref, firstLine(out))
	}
	return nil
}

// beginPushTransaction takes the per-repository update lock, re-reads every
// expected old OID, and persists the prepared record (§12.3 step 4).
func (s *server) beginPushTransaction(work *pushWork) error {
	sess := work.sess
	lock, err := acquirePushLock(work.lockPath)
	if err != nil {
		return status.Errorf(codes.ResourceExhausted, "repository %s is locked by another push: %v", sess.repo.ID, err)
	}
	sess.lockRelease = lock
	current, err := currentRefsEnv(work.runner, sess.gitDir, gitengine.ExecEnv())
	if err != nil {
		return status.Errorf(codes.Internal, "read refs: %v", err)
	}
	expected := make(map[string]string, len(sess.commands))
	proposed := make(map[string]string, len(sess.commands))
	for _, cmd := range sess.commands {
		old, exists := current[cmd.Ref]
		if cmd.isDelete() {
			if !exists || old != cmd.Old {
				return status.Errorf(codes.InvalidArgument, "stale ref info for %s; fetch first", cmd.Ref)
			}
			expected[cmd.Ref] = cmd.Old
		} else if exists && old != cmd.Old {
			return status.Errorf(codes.InvalidArgument, "stale ref info for %s: advertised %s, sent %s; fetch first",
				cmd.Ref, old, cmd.Old)
		} else {
			expected[cmd.Ref] = old // empty for a create
		}
		proposed[cmd.Ref] = cmd.New
	}
	prev, err := state.LoadPublisher(sess.stateDir)
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "read publisher state: %v", err)
	}
	sequence := int64(1)
	if prev != nil {
		sequence = prev.Sequence + 1
	}
	work.record = &pushTransaction{
		Format:       pushTransactionFormat,
		Session:      sess.id,
		RepositoryID: sess.repo.ID,
		GitDir:       sess.gitDir,
		StateDir:     sess.stateDir,
		Phase:        pushPhasePrepared,
		Expected:     expected,
		Proposed:     proposed,
		Sequence:     sequence,
		Quarantine:   sess.quarantine,
		CreatedAt:    time.Now().Unix(),
		UpdatedAt:    time.Now().Unix(),
	}
	if err := s.savePushTransaction(work.record); err != nil {
		return status.Errorf(codes.Internal, "persist push transaction: %v", err)
	}
	return nil
}

// commitPush builds and seeds the frozen candidate, then performs the atomic
// ref transaction (§12.3 steps 5–6). Everything before the ref transaction
// aborts cleanly; afterwards, failures finish the publication on recovery.
func (s *server) commitPush(ctx context.Context, work *pushWork) (string, error) {
	if err := s.preparePushCandidate(ctx, work); err != nil {
		return "", err
	}
	if err := s.seedPushCandidate(ctx, work); err != nil {
		return "", err
	}
	if err := verifyExpectedRefs(work); err != nil {
		return "", err
	}
	if err := s.savePushPhase(work, pushPhaseCommitting); err != nil {
		return "", err
	}
	// Past this point the push never rolls back (§12.3): migrating the
	// quarantined objects and the atomic ref transaction are the commit.
	if err := executeCommit(work); err != nil {
		return "", err
	}
	if err := s.finalizePush(work); err != nil {
		return "", err
	}
	if err := s.savePushPhase(work, pushPhaseCommitted); err != nil {
		return "", err
	}
	return work.record.Locator, nil
}

// verifyExpectedRefs re-reads every old OID under the update lock and aborts
// when the repository moved underneath the push (§12.3 step 6).
func verifyExpectedRefs(work *pushWork) error {
	current, err := currentRefsEnv(work.runner, work.sess.gitDir, gitengine.ExecEnv())
	if err != nil {
		return status.Errorf(codes.Internal, "re-read refs: %v", err)
	}
	for ref, old := range work.record.Expected {
		now, exists := current[ref]
		if old == "" {
			if exists {
				return status.Errorf(codes.Aborted, "ref %s appeared during the push; retry", ref)
			}
			continue
		}
		if !exists || now != old {
			return status.Errorf(codes.Aborted, "ref %s moved during the push; retry", ref)
		}
	}
	return nil
}

// savePushPhase persists a phase transition on the transaction record. The
// in-memory phase only advances when the record is safely on disk, so an
// error path always sees the last durable phase.
func (s *server) savePushPhase(work *pushWork, phase string) error {
	previous := work.record.Phase
	work.record.Phase = phase
	work.record.UpdatedAt = time.Now().Unix()
	if err := s.savePushTransaction(work.record); err != nil {
		work.record.Phase = previous
		return status.Errorf(codes.Internal, "persist %s phase: %v", phase, err)
	}
	return nil
}

// executeCommit performs the commit point: quarantined objects migrate into
// the live object database, then the refs move in one atomic transaction.
func executeCommit(work *pushWork) error {
	sess := work.sess
	if sess.quarantine != "" {
		if err := migrateQuarantine(sess.quarantine, filepath.Join(sess.gitDir, "objects")); err != nil {
			return status.Errorf(codes.Internal, "migrate quarantined objects: %v", err)
		}
	}
	if err := atomicRefUpdate(work.runner, sess.gitDir, work.record.Proposed, work.record.Expected); err != nil {
		return status.Errorf(codes.Internal, "ref transaction failed: %v", err)
	}
	return nil
}

// preparePushCandidate builds the frozen candidate: a bare mirror whose refs
// are exactly the proposed values and whose objects resolve quarantine-first
// through the live database, then the publisher pipeline on top (§12.3
// step 5). Live refs and the pointer never change here.
func (s *server) preparePushCandidate(ctx context.Context, work *pushWork) error {
	sess := work.sess
	candidateDir, headRef, err := writeCandidateMirror(work)
	if err != nil {
		return err
	}
	repo, err := work.runner.Open(ctx, candidateDir)
	if err != nil {
		return status.Errorf(codes.Internal, "open candidate mirror: %v", err)
	}
	prev, err := state.LoadPublisher(sess.stateDir)
	if err != nil {
		return status.Errorf(codes.FailedPrecondition, "read publisher state: %v", err)
	}
	headOID := work.record.Proposed[headRef]
	refSet := wireRefSet(headRef, work.record.Proposed)
	candidate, err := publish.PrepareCandidate(ctx, publish.Options{Now: time.Now, Trackers: s.trackers, NoTrackers: s.noTrackers},
		work.key, refSet, sess.stateDir, prev, work.record.Sequence, work.runner, repo)
	if err != nil {
		return status.Errorf(codes.Internal, "build candidate: %v", err)
	}
	work.candidate = candidate
	work.record.Digest = candidate.Digest
	work.record.HeadRef = headRef
	work.record.HeadOID = headOID
	work.record.Artifacts = recordArtifacts(candidate.Chunks)
	work.record.Snapshot = recordArtifacts([]artifact.Descriptor{candidate.SnapshotArtifact})[0]
	if err := s.savePushTransaction(work.record); err != nil {
		return status.Errorf(codes.Internal, "persist candidate: %v", err)
	}
	return nil
}

// writeCandidateMirror materializes the bare mirror the unmodified publisher
// pipeline plans against: refs exactly at the proposed values, objects
// resolving quarantine-first through the live database (§12.3 step 5). Live
// refs and the pointer never change here.
func writeCandidateMirror(work *pushWork) (string, string, error) {
	sess := work.sess
	candidateDir := filepath.Join(work.txDir, "candidate")
	if err := os.MkdirAll(candidateDir, 0o700); err != nil {
		return "", "", status.Errorf(codes.Internal, "create candidate mirror: %v", err)
	}
	if out, err := runGitEnv(work.runner, "", gitengine.ExecEnv(), "init", "--bare", "-q", candidateDir); err != nil {
		return "", "", status.Errorf(codes.Internal, "init candidate mirror: %s", firstLine(out))
	}
	alternates := strings.Join([]string{sess.quarantine, filepath.Join(sess.gitDir, "objects")}, "\n") + "\n"
	altPath := filepath.Join(candidateDir, "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(altPath), 0o700); err != nil {
		return "", "", status.Errorf(codes.Internal, "prepare candidate objects: %v", err)
	}
	if err := os.WriteFile(altPath, []byte(alternates), 0o600); err != nil {
		return "", "", status.Errorf(codes.Internal, "write candidate alternates: %v", err)
	}
	headRef, err := chooseHeadRef(sess.stateDir, work.record.Proposed)
	if err != nil {
		return "", "", status.Errorf(codes.InvalidArgument, "%v", err)
	}
	if err := writeCandidateRefs(candidateDir, work.record.Proposed, headRef); err != nil {
		return "", "", err
	}
	return candidateDir, headRef, nil
}

// writeCandidateRefs lays the proposed refs down as loose refs and points
// HEAD at the mirror's head reference.
func writeCandidateRefs(candidateDir string, proposed map[string]string, headRef string) error {
	for ref, oid := range proposed {
		refPath := filepath.Join(candidateDir, ref)
		if err := os.MkdirAll(filepath.Dir(refPath), 0o700); err != nil {
			return status.Errorf(codes.Internal, "write candidate ref: %v", err)
		}
		if err := os.WriteFile(refPath, []byte(oid+"\n"), 0o600); err != nil {
			return status.Errorf(codes.Internal, "write candidate ref %s: %v", ref, err)
		}
	}
	headPath := filepath.Join(candidateDir, "HEAD")
	if err := os.WriteFile(headPath, []byte("ref: "+headRef+"\n"), 0o600); err != nil {
		return status.Errorf(codes.Internal, "write candidate HEAD: %v", err)
	}
	return nil
}

// seedPushCandidate starts the durable daemon seed for the candidate's exact
// artifacts (§12.3 step 5): the daemon's shared engine serves them before the
// commit point, so a committed push is instantly seedable.
func (s *server) seedPushCandidate(ctx context.Context, work *pushWork) error {
	root := publish.DataDir(work.sess.stateDir)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for _, mi := range work.candidate.Metainfos {
		if _, err := s.engine.Seed(ctx, root, mi); err != nil {
			return status.Errorf(codes.Internal, "seed candidate artifact: %v", err)
		}
		work.seeded = append(work.seeded, mi)
	}
	return nil
}

// finalizePush confirms the prepared candidate is fully staged and writes
// the publisher state and pointer for the exact committed snapshot (§12.3
// step 7). It runs after the ref transaction: a failure here is recovery
// work, never a rollback.
func (s *server) finalizePush(work *pushWork) error {
	if s.finalizeHook != nil {
		if err := s.finalizeHook(); err != nil {
			return err
		}
	}
	sess := work.sess
	s.addRecordSeeds(sess.repo.ID, work.seeded)
	pointerFile := recordedPointerPath(sess.stateDir)
	input := publish.FinalizeInput{
		Sequence:         work.record.Sequence,
		Digest:           work.record.Digest,
		HeadRef:          work.record.HeadRef,
		HeadOID:          work.record.HeadOID,
		Refs:             work.record.Proposed,
		Chunks:           work.candidate.Chunks,
		SnapshotArtifact: work.candidate.SnapshotArtifact,
		Trackers:         s.trackers,
	}
	if err := publish.FinalizeRecorded(work.key, sess.stateDir, pointerFile, s.engine.Addrs(), input); err != nil {
		return status.Errorf(codes.Internal, "publish committed snapshot: %v", err)
	}
	link, err := magnet.New(work.record.Snapshot.InfoHash,
		work.record.Snapshot.Name, work.record.Snapshot.Size, s.engine.Addrs(), s.flatTrackers())
	if err != nil {
		return status.Errorf(codes.Internal, "build locator: %v", err)
	}
	work.record.Locator = link.String()
	return nil
}

// abortPush unwinds a failure before the commit point: quarantine and
// candidate directories go, the daemon stops seeding candidate artifacts,
// the transaction record goes, and nothing about the repository changed.
func (s *server) abortPush(work *pushWork, cause error) {
	if work.record != nil {
		work.record.Phase = pushPhaseDegraded
		work.record.LastError = cause.Error()
		work.record.UpdatedAt = time.Now().Unix()
		_ = s.savePushTransaction(work.record)
		_ = os.Remove(work.recordPath())
	}
	for _, mi := range work.seeded {
		_ = s.engine.Unseed(mi)
	}
	_ = os.RemoveAll(work.txDir)
}

// finishPush releases the session's resources after a committed push: the
// transaction record stays for retry attachment, the scratch directories go.
func (s *server) finishPush(work *pushWork, locator string) {
	_ = os.RemoveAll(filepath.Join(work.txDir, "candidate"))
	if work.sess.quarantine != "" {
		_ = os.RemoveAll(work.sess.quarantine)
	}
	releasePushLock(work.sess.lockRelease)
}

func (s *server) pushTxDir(session string) string {
	return filepath.Join(NewLayout(s.root).Transactions, session)
}

func (w *pushWork) recordPath() string {
	return filepath.Join(w.txDir, "transaction.json")
}

// savePushTransaction atomically persists one phase of the record.
func (s *server) savePushTransaction(rec *pushTransaction) error {
	dir := s.pushTxDir(rec.Session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "transaction.json")
	return fsx.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// addRecordSeeds registers the daemon's live seed set for a committed record,
// so Stop/registry accounting keeps serving the new artifacts.
func (s *server) addRecordSeeds(repoID string, metainfos [][]byte) {
	s.seedMu.Lock()
	defer s.seedMu.Unlock()
	s.seeds[repoID] = append(s.seeds[repoID], metainfos...)
}

// pushLockFile names the per-repository update lock inside the transactions
// directory (§12.3 step 4: it excludes other pushes).
func pushLockFile(root, repoID string) string {
	return filepath.Join(NewLayout(root).Transactions, repoID+".lock")
}

// acquirePushLock creates the lock file; a lock older than the staleness
// bound is a crashed push and is reclaimed.
func acquirePushLock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > pushLockStaleAfter {
			_ = os.Remove(path)
			f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		}
	}
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return func() { _ = os.Remove(path) }, nil
}

func releasePushLock(release func()) {
	if release != nil {
		release()
	}
}

// migrateQuarantine moves every quarantined object into the live object
// database: loose objects and packs by rename, the same promotion Git's
// receive-pack performs when its quarantine closes (§12.3 step 6).
func migrateQuarantine(quarantine, live string) error {
	return filepath.WalkDir(quarantine, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasSuffix(path, ".keep") {
			return nil
		}
		rel, err := filepath.Rel(quarantine, path)
		if err != nil {
			return err
		}
		target := filepath.Join(live, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.Rename(path, target)
	})
}

// atomicRefUpdate applies every proposed ref in one canonical Git ref
// transaction: update-ref --stdin treats the whole command stream as
// all-or-nothing, and each command carries its expected old value, so a
// concurrent move aborts the transaction instead of overwriting it.
func atomicRefUpdate(runner *gitengine.Engine, gitDir string, proposed, expected map[string]string) error {
	var b strings.Builder
	names := make([]string, 0, len(proposed))
	for ref := range proposed {
		names = append(names, ref)
	}
	sortStrings(names)
	for _, ref := range names {
		newOID := proposed[ref]
		old := expected[ref]
		if old == "" {
			// A create: the expected old value is the zero OID.
			old = pushZeroOID
		}
		b.WriteString(fmt.Sprintf("update %s %s %s\n", ref, newOID, old))
	}
	out, err := runGitEnvStdin(runner, gitDir, gitengine.ExecEnv(), b.String(), "update-ref", "--stdin")
	if err != nil {
		return fmt.Errorf("%s", firstLine(out))
	}
	return nil
}

// chooseHeadRef picks the frozen candidate's HEAD: the previous head when it
// survives, otherwise the first branch, otherwise the first ref.
func chooseHeadRef(stateDir string, proposed map[string]string) (string, error) {
	if prev, err := state.LoadPublisher(stateDir); err != nil {
		return "", err
	} else if prev != nil && prev.HeadRef != "" {
		if _, ok := proposed[prev.HeadRef]; ok {
			return prev.HeadRef, nil
		}
	}
	names := make([]string, 0, len(proposed))
	for ref := range proposed {
		names = append(names, ref)
	}
	sortStrings(names)
	for _, ref := range names {
		if strings.HasPrefix(ref, "refs/heads/") {
			return ref, nil
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no refs proposed")
	}
	return names[0], nil
}

// recordArtifacts narrows staged descriptors to their durable identity.
func recordArtifacts(descs []artifact.Descriptor) []artifactRecord {
	records := make([]artifactRecord, 0, len(descs))
	for _, d := range descs {
		records = append(records, artifactRecord{
			InfoHash: d.InfoHash,
			SHA256:   d.SHA256,
			Size:     d.Size,
			Name:     d.Name,
			Path:     d.Path,
		})
	}
	return records
}

// sortStrings sorts in place (kept local so this file needs no extra import).
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// firstLine trims output to its first line for error messages.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// recordedPointerPath returns the pointer location the publisher recorded in
// its state, falling back to the default <git-dir>/got/pointer.json. A push
// must advance the pointer copy consumers actually hold (§12.3 step 7).
func recordedPointerPath(stateDir string) string {
	if rec, err := state.LoadPublisher(stateDir); err == nil && rec.PointerPath != "" {
		return rec.PointerPath
	}
	return filepath.Join(stateDir, "pointer.json")
}
