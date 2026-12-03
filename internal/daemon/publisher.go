// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pijalu/gittorent/internal/gitengine"
	"github.com/pijalu/gittorent/internal/gitproto"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/refs"
	"github.com/pijalu/gittorent/internal/state"
	"github.com/pijalu/gittorent/internal/version"
)

// Receive-pack bounds (§12.2): every push session is finite in bytes, frames,
// wall clock, and concurrency. maxPushPackBytes is the default policy pack
// bound; per-repository policy may only lower it.
const (
	maxPushFrameBytes     = 1 << 20
	maxPushTotalBytes     = 1 << 30
	defaultMaxPackBytes   = 512 << 20
	maxPushSessions       = 4
	pushIdleTimeout       = 2 * time.Minute
	pushSessionTimeout    = 30 * time.Minute
	pushLockStaleAfter    = time.Hour
	pushCommandCountLimit = 1024
	pushZeroOID           = "0000000000000000000000000000000000000000"
)

// pushAgentCapability is the agent= line advertised to Git clients.
var pushAgentCapability = "agent=got/" + version.String()

// pushPolicy is a repository's write policy (§12.1). The default denies
// deletes, non-fast-forward updates, and hidden refs; a repository may
// loosen deletes and non-fast-forward but never the namespaces or the
// protocol bounds.
type pushPolicy struct {
	AllowDeletes        bool
	AllowNonFastForward bool
	MaxPackBytes        int64
}

// defaultPushPolicy is every repository's policy until an operator changes it.
func defaultPushPolicy() pushPolicy {
	return pushPolicy{MaxPackBytes: defaultMaxPackBytes}
}

// advertisedCapabilities lists exactly what this implementation enforces
// (§12.2): report-status results, side-band progress framing, all-ref
// atomicity, the SHA-1 object format, and delete-refs only when policy
// allows deletes.
func (p pushPolicy) advertisedCapabilities() string {
	caps := []string{"report-status", "side-band-64k", "atomic", "object-format=sha1", pushAgentCapability}
	if p.AllowDeletes {
		caps = append(caps, "delete-refs")
	}
	return strings.Join(caps, " ")
}

// supportedClientCapabilities is the whitelist a client may send back. A
// required capability outside it fails the session before pack acceptance.
var supportedClientCapabilities = map[string]bool{
	"report-status": true,
	"side-band-64k": true,
	"quiet":         true,
	"atomic":        true,
	"delete-refs":   true,
	"object-format": true, // value-checked separately
	"agent":         true, // informational
	"session-id":    true, // informational
}

// pushSessions bounds concurrent receive-pack sessions globally and per
// repository (§12.2).
type pushSessions struct {
	mu       sync.Mutex
	global   int
	byServer map[string]int
}

func newPushSessions() *pushSessions {
	return &pushSessions{byServer: make(map[string]int)}
}

// begin claims one session slot; ok is false at a cap.
func (ps *pushSessions) begin(repoID string) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.global >= maxPushSessions || ps.byServer[repoID] >= 1 {
		return false
	}
	ps.global++
	ps.byServer[repoID]++
	return true
}

// end releases a claimed slot.
func (ps *pushSessions) end(repoID string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.global--
	ps.byServer[repoID]--
	if ps.byServer[repoID] <= 0 {
		delete(ps.byServer, repoID)
	}
}

// pushCommand is one proposed ref update from the client.
type pushCommand struct {
	Old string
	New string
	Ref string
}

func (c pushCommand) isDelete() bool { return c.New == pushZeroOID }
func (c pushCommand) isCreate() bool { return c.Old == pushZeroOID }

// ReceivePack runs one authenticated push session (§12.2). The stream is a
// byte pipe: header frame, then Git's receive-pack protocol bytes.
func (s *server) ReceivePack(stream gotdv1.Publisher_ReceivePackServer) error {
	ctx := stream.Context()
	if s.isStopping() {
		return status.Error(codes.Unavailable, "daemon stopping")
	}
	sess, err := s.openPushSession(stream)
	if err != nil {
		return err
	}
	defer s.closePushSession(sess)
	return s.runPushSession(ctx, sess, stream)
}

// pushSession carries one client's negotiated state.
type pushSession struct {
	id           string // the header's idempotency key, reused across retries
	repo         Repository
	gitDir       string
	stateDir     string
	policy       pushPolicy
	commands     []pushCommand
	sideBand     bool
	reportStatus bool
	atomic       bool
	decoder      *gitproto.Decoder
	packBytes    int64
	totalBytes   int64
	// quarantine is the push's private object directory, set once pack data
	// starts arriving; lockRelease frees the per-repository update lock.
	quarantine  string
	lockRelease func()
}

// openPushSession reads and validates the header frame and claims a session
// slot. Every authorization happens before any pack byte is read (§12.3
// step 1).
func (s *server) openPushSession(stream gotdv1.Publisher_ReceivePackServer) (*pushSession, error) {
	ctx := stream.Context()
	hdr, err := readPushHeader(ctx, stream)
	if err != nil {
		return nil, err
	}
	repoID := hdr.GetRepositoryId()
	rec, err := s.resolveWritableRepository(repoID)
	if err != nil {
		return nil, err
	}
	if err := authorizePushCaller(ctx, repoID); err != nil {
		return nil, err
	}
	gitDir := rec.Source
	key, keyErr := publish.LoadKey(gitDir)
	if keyErr != nil || !key.PostQuantum() || key.ID() != repoID {
		return nil, status.Errorf(codes.PermissionDenied, "repository %s is not writable through receive-pack", repoID)
	}
	if !s.pushSems.begin(repoID) {
		return nil, status.Errorf(codes.ResourceExhausted, "a push to %s is already in progress", repoID)
	}
	return &pushSession{
		id:       hdr.GetHeader().GetIdempotencyKey(),
		repo:     rec,
		gitDir:   gitDir,
		stateDir: state.PublisherDir(gitDir),
		policy:   s.pushPolicy,
		decoder:  gitproto.NewDecoder(nil),
	}, nil
}

// readPushHeader reads and validates the session-opening frame.
func readPushHeader(ctx context.Context, stream gotdv1.Publisher_ReceivePackServer) (*gotdv1.ReceiveHeader, error) {
	frame, err := recvFrame(ctx, stream, pushIdleTimeout)
	if err != nil {
		return nil, err
	}
	hdr := frame.GetHeader()
	if hdr == nil {
		return nil, status.Error(codes.InvalidArgument, "the first ReceivePack frame must carry the session header")
	}
	if err := checkVersion(hdr.Header); err != nil {
		return nil, err
	}
	if hdr.GetRepositoryId() == "" {
		return nil, status.Error(codes.InvalidArgument, "repository_id is required")
	}
	return hdr, nil
}

// resolveWritableRepository looks the repository up in the registry and
// refuses unknown, non-publisher, disabled, and degraded targets. The refusal
// is identical for unknown and non-writable targets so the endpoint cannot
// enumerate repositories (§12.1).
func (s *server) resolveWritableRepository(repoID string) (Repository, error) {
	rec, ok := s.reg.Get(repoID)
	if !ok || rec.Kind != KindPublisher {
		return Repository{}, status.Errorf(codes.PermissionDenied, "repository %s is not writable through receive-pack", repoID)
	}
	if !rec.Enabled {
		return Repository{}, status.Errorf(codes.FailedPrecondition, "repository %s is disabled", repoID)
	}
	if rec.Degraded {
		return Repository{}, status.Errorf(codes.FailedPrecondition, "repository %s is degraded and needs operator recovery", repoID)
	}
	return rec, nil
}

// authorizePushCaller refuses remote (TLS-plane) callers without the
// administrator flag; local-plane callers are the daemon's own user (§12.1).
func authorizePushCaller(ctx context.Context, repoID string) error {
	if !callerIsRemote(ctx) {
		return nil
	}
	user, _ := ctx.Value(remoteUserKey{}).(remoteUser)
	if !user.admin {
		return status.Errorf(codes.PermissionDenied, "receive-pack on %s requires an administrator account", repoID)
	}
	return nil
}

func (s *server) closePushSession(sess *pushSession) {
	s.pushSems.end(sess.repo.ID)
}

// replayCommittedPush attaches a retry to its committed record: the record
// keyed by the session's idempotency key, for the same repository, replays
// its recorded locator (§12.2).
func (s *server) replayCommittedPush(sess *pushSession) (string, bool) {
	if sess.id == "" {
		return "", false
	}
	rec, err := loadPushTransaction(s.pushTxDir(sess.id))
	if err != nil || rec.Phase != pushPhaseCommitted || rec.RepositoryID != sess.repo.ID {
		return "", false
	}
	return rec.Locator, true
}

// runPushSession advertises, reads commands, and drives the pack phases.
func (s *server) runPushSession(ctx context.Context, sess *pushSession, stream gotdv1.Publisher_ReceivePackServer) error {
	runner, err := gitengine.Open(ctx)
	if err != nil {
		return status.Errorf(codes.Unavailable, "git: %v", err)
	}
	current, err := runner.CurrentRefs(ctx, sess.gitDir)
	if err != nil {
		return status.Errorf(codes.Internal, "read refs: %v", err)
	}
	sess.commands = nil // filled by readCommands
	if err := sendAdvertisement(stream, current, sess.policy); err != nil {
		return err
	}
	if err := sess.readCommands(ctx, stream); err != nil {
		return err
	}
	if len(sess.commands) == 0 {
		return s.sendPushStatus(stream, sess, codes.OK, "no ref updates requested", "", "")
	}
	if locator, ok := s.replayCommittedPush(sess); ok {
		// A retry that reuses a committed session's idempotency key gets the
		// recorded outcome and never re-applies the push (§12.2).
		return s.sendPushStatus(stream, sess, codes.OK, "", sess.id, locator)
	}
	work := &pushWork{
		sess:     sess,
		stream:   stream,
		runner:   runner,
		txDir:    s.pushTxDir(sess.id),
		lockPath: pushLockFile(s.root, sess.repo.ID),
	}
	if err := s.openPushWork(ctx, work); err != nil {
		return err
	}
	locator, err := s.runPushPhases(ctx, work)
	if err != nil {
		return s.sendPushStatus(stream, sess, status.Code(err), status.Convert(err).Message(), sess.id, "")
	}
	return s.sendPushStatus(stream, sess, codes.OK, "", sess.id, locator)
}

// openPushWork loads the session's signing key and fails fast when the
// engine cannot serve receive-pack at all.
func (s *server) openPushWork(ctx context.Context, work *pushWork) error {
	key, err := publish.LoadKey(work.sess.gitDir)
	if err != nil || !key.PostQuantum() || key.ID() != work.sess.repo.ID {
		return status.Errorf(codes.PermissionDenied, "repository %s has no usable signing key", work.sess.repo.ID)
	}
	work.key = key
	return nil
}

// sendAdvertisement writes Git's ref advertisement: one line per published
// ref with the enforced capabilities on the first line, then flush.
func sendAdvertisement(stream gotdv1.Publisher_ReceivePackServer, current map[string]string, policy pushPolicy) error {
	caps := policy.advertisedCapabilities()
	names := make([]string, 0, len(current))
	for name := range current {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	first := true
	if len(names) == 0 {
		b.WriteString(gitproto.Encode(pushZeroOID + " capabilities^{}\x00" + caps))
	} else {
		for _, name := range names {
			line := current[name] + " " + name
			if first {
				line += "\x00" + caps
				first = false
			}
			b.WriteString(gitproto.Encode(line))
		}
	}
	b.WriteString(gitproto.Flush())
	return stream.Send(&gotdv1.ReceiveEvent{Payload: &gotdv1.ReceiveEvent_Data{Data: []byte(b.String())}})
}

// readCommands consumes pkt-line frames up to the section flush, parses the
// proposed ref updates and the client's capability selection, and validates
// each command against policy and ref syntax before any pack byte is read.
func (sess *pushSession) readCommands(ctx context.Context, stream gotdv1.Publisher_ReceivePackServer) error {
	first := true
	for {
		payload, isFlush, err := sess.recvLine(ctx, stream)
		if err != nil {
			return err
		}
		if isFlush {
			return nil
		}
		if payload == "" {
			continue
		}
		line := gitproto.FirstLine(payload)
		if first {
			first = false
			line = sess.parseClientCapabilities(line)
		}
		cmd, ok := parsePushCommand(line)
		if !ok {
			return status.Errorf(codes.InvalidArgument, "malformed receive-pack command %q", line)
		}
		if err := sess.checkCommand(cmd); err != nil {
			return err
		}
		sess.commands = append(sess.commands, cmd)
		if len(sess.commands) > pushCommandCountLimit {
			return status.Errorf(codes.InvalidArgument, "too many ref updates in one push (limit %d)", pushCommandCountLimit)
		}
	}
}

// parseClientCapabilities splits the first command line at the NUL, refuses
// any capability outside the enforced whitelist, and records what the client
// selected. Unknown required capabilities fail before pack acceptance (§12.2).
func (sess *pushSession) parseClientCapabilities(line string) string {
	idx := strings.IndexByte(line, 0)
	if idx < 0 {
		return line
	}
	for _, capability := range strings.Fields(line[idx+1:]) {
		name, value, _ := strings.Cut(capability, "=")
		if err := sess.applyClientCapability(name, value); err != nil {
			return "\x00unsupported-capability:" + name
		}
	}
	return line[:idx]
}

// applyClientCapability records one negotiated capability and checks it
// against the session's write policy.
func (sess *pushSession) applyClientCapability(name, value string) error {
	if !supportedClientCapabilities[name] {
		return errUnsupportedCapability
	}
	switch name {
	case "side-band-64k":
		sess.sideBand = true
	case "report-status":
		sess.reportStatus = true
	case "atomic":
		sess.atomic = true
	case "delete-refs":
		if !sess.policy.AllowDeletes {
			return errUnsupportedCapability
		}
	case "object-format":
		if value != "sha1" {
			return errUnsupportedCapability
		}
	}
	return nil
}

// errUnsupportedCapability marks a capability the server refuses to
// negotiate; the refusal rides the malformed-command path (§12.2).
var errUnsupportedCapability = errors.New("unsupported capability")

// parsePushCommand reads one "<old> <new> <ref>" line.
func parsePushCommand(line string) (pushCommand, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return pushCommand{}, false
	}
	return pushCommand{Old: fields[0], New: fields[1], Ref: fields[2]}, true
}

// checkCommand validates one proposed update against syntax and policy
// before the pack arrives (§12.3 step 1).
func (sess *pushSession) checkCommand(cmd pushCommand) error {
	if !refs.ValidOID(cmd.Old) || !refs.ValidOID(cmd.New) {
		return status.Errorf(codes.InvalidArgument, "malformed object id for %s", cmd.Ref)
	}
	if !refs.IsPublic(cmd.Ref) {
		return status.Errorf(codes.PermissionDenied, "ref %s is outside the published namespaces", cmd.Ref)
	}
	if cmd.isDelete() {
		if !sess.policy.AllowDeletes {
			return status.Errorf(codes.PermissionDenied, "deleting %s is denied by policy", cmd.Ref)
		}
		if !sess.sideBand && !sess.reportStatus {
			// Deletes without report-status cannot be reported per-ref; Git
			// always negotiates report-status here, so refuse the odd case.
			return status.Errorf(codes.InvalidArgument, "deleting %s requires report-status", cmd.Ref)
		}
	}
	return nil
}

// recvFrame reads one ReceivePack frame under an idle deadline so a stalled
// client holds no server state for long (§12.2).
func recvFrame(ctx context.Context, stream gotdv1.Publisher_ReceivePackServer, idle time.Duration) (*gotdv1.ReceiveFrame, error) {
	frame, err := recvPackFrame(ctx, stream)
	if err != nil {
		return nil, err
	}
	if frame == nil {
		return nil, status.Errorf(codes.InvalidArgument, "the session ended before the protocol section completed")
	}
	if data := frame.GetData(); len(data) > maxPushFrameBytes {
		return nil, status.Errorf(codes.InvalidArgument, "receive-pack frame of %d bytes exceeds the %d byte frame limit", len(data), maxPushFrameBytes)
	}
	return frame, nil
}

// recvPackFrame reads one frame, returning (nil, nil) at the client's clean
// end of stream: the pack phase's delimiter, exactly as Git delimits the
// pack by the client closing its side.
func recvPackFrame(ctx context.Context, stream gotdv1.Publisher_ReceivePackServer) (*gotdv1.ReceiveFrame, error) {
	type result struct {
		frame *gotdv1.ReceiveFrame
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		frame, err := stream.Recv()
		ch <- result{frame, err}
	}()
	timer := time.NewTimer(pushIdleTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			if errors.Is(r.err, io.EOF) {
				return nil, nil
			}
			return nil, status.Errorf(codes.Unknown, "receive-pack stream: %v", r.err)
		}
		return r.frame, nil
	case <-timer.C:
		return nil, status.Errorf(codes.DeadlineExceeded, "receive-pack idle timeout after %s", pushIdleTimeout)
	case <-ctx.Done():
		return nil, status.Errorf(codes.Canceled, "receive-pack session canceled")
	}
}

// recvLine feeds data frames into the decoder until one complete pkt-line
// or flush emerges.
func (sess *pushSession) recvLine(ctx context.Context, stream gotdv1.Publisher_ReceivePackServer) (string, bool, error) {
	for {
		if payload, isFlush, ok := sess.decoder.Next(); ok {
			return payload, isFlush, nil
		}
		frame, err := recvFrame(ctx, stream, pushIdleTimeout)
		if err != nil {
			return "", false, err
		}
		data := frame.GetData()
		if hdr := frame.GetHeader(); hdr != nil {
			return "", false, status.Error(codes.InvalidArgument, "unexpected second session header")
		}
		sess.totalBytes += int64(len(data))
		if sess.totalBytes > maxPushTotalBytes {
			return "", false, status.Errorf(codes.ResourceExhausted, "push exceeds the %d byte session limit", maxPushTotalBytes)
		}
		sess.decoder.Feed(data)
	}
}

// sendPushStatus sends the terminal ReceiveStatus event: report-status bytes
// when the protocol negotiated them, then the structured outcome.
func (s *server) sendPushStatus(stream gotdv1.Publisher_ReceivePackServer, sess *pushSession,
	code codes.Code, message, jobID, locator string,
) error {
	if sess.reportStatus {
		var report strings.Builder
		if code == codes.OK {
			report.WriteString(gitproto.Encode("unpack ok"))
			for _, cmd := range sess.commands {
				report.WriteString(gitproto.Encode("ok " + cmd.Ref))
			}
		} else {
			reason := message
			report.WriteString(gitproto.Encode("unpack " + reason))
			for _, cmd := range sess.commands {
				report.WriteString(gitproto.Encode("ng " + cmd.Ref + " " + reason))
			}
		}
		report.WriteString(gitproto.Flush())
		body := []byte(report.String())
		if sess.sideBand {
			body = wrapSideBand(1, body)
		}
		body = append(body, gitproto.Flush()...)
		if err := stream.Send(&gotdv1.ReceiveEvent{Payload: &gotdv1.ReceiveEvent_Data{Data: body}}); err != nil {
			return err
		}
	}
	proto := pushOutcomeCode(code)
	return stream.Send(&gotdv1.ReceiveEvent{Payload: &gotdv1.ReceiveEvent_Status{Status: &gotdv1.ReceiveStatus{
		Code:    proto,
		Message: message,
		JobId:   jobID,
		Locator: locator,
	}}})
}

// pushOutcomeCode maps a gRPC code onto the stable protocol outcome.
func pushOutcomeCode(code codes.Code) gotdv1.ErrorCode {
	switch code {
	case codes.OK:
		return gotdv1.ErrorCode_ERROR_CODE_OK
	case codes.PermissionDenied:
		return gotdv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED
	case codes.InvalidArgument:
		return gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
	case codes.ResourceExhausted:
		return gotdv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED
	case codes.FailedPrecondition:
		return gotdv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION
	case codes.Unavailable:
		return gotdv1.ErrorCode_ERROR_CODE_UNAVAILABLE
	case codes.Unimplemented:
		return gotdv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
	default:
		return gotdv1.ErrorCode_ERROR_CODE_INTERNAL
	}
}

// wrapSideBand chunks one payload into side-band frames on band.
func wrapSideBand(band byte, payload []byte) []byte {
	var out []byte
	for len(payload) > 0 {
		n := gitproto.SideBandMaxPayload
		if len(payload) < n {
			n = len(payload)
		}
		out = append(out, gitproto.SideBand(band, payload[:n])...)
		payload = payload[n:]
	}
	return out
}
