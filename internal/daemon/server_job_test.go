// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// maxLocatorChars is defined in server_job.go (production bound); the tests
// reuse it for the oversize-locator refusal.

// newJobTestServer builds a server without network planes, for direct
// method-level tests of job control. The caller drives srv.jobs directly to
// stage deterministic queue states.
func newJobTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	srv, err := newServer(root, WithCacheRoot(filepath.Join(root, "cache")))
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.engine.Close() })
	if err := srv.recoverState(); err != nil {
		t.Fatalf("recoverState: %v", err)
	}
	// The RPC methods submit into the same dispatcher the daemon loop runs;
	// drive it here so staged jobs actually execute.
	ctx, cancel := context.WithCancel(context.Background())
	go srv.jobs.Serve(ctx)
	t.Cleanup(cancel)
	return srv
}

// serveForTestAt runs Serve against a prepared state root, so tests can lay
// down on-disk state (counters) before the daemon reads it.
func serveForTestAt(t *testing.T, root string, opts ...ServeOption) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root, opts...) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not drain after context cancel")
		}
	})
	select {
	case err := <-done:
		t.Fatalf("daemon Serve exited during startup: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	waitHealthy(t, root)
}

// waitUntil polls cond until it holds or the deadline passes. diag, when
// non-nil, explains what the condition saw at the deadline.
func waitUntil(t *testing.T, what string, timeout time.Duration, cond func() bool, diag ...func() string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(diag) > 0 && diag[0] != nil {
		t.Fatalf("%s: condition never held within %s: %s", what, timeout, diag[0]())
	}
	t.Fatalf("%s: condition never held within %s", what, timeout)
}

// fakeWatchStream is an in-memory WatchJob stream. gate, when non-nil,
// blocks every Send until it closes or the stream context ends.
type fakeWatchStream struct {
	ctx  context.Context
	gate chan struct{}

	mu     sync.Mutex
	events []*gotdv1.JobEvent
}

func (f *fakeWatchStream) Context() context.Context     { return f.ctx }
func (f *fakeWatchStream) SetHeader(metadata.MD) error  { return nil }
func (f *fakeWatchStream) SendHeader(metadata.MD) error { return nil }
func (f *fakeWatchStream) SetTrailer(metadata.MD)       {}
func (f *fakeWatchStream) SendMsg(any) error            { return nil }
func (f *fakeWatchStream) RecvMsg(any) error            { return nil }
func (f *fakeWatchStream) Send(ev *gotdv1.JobEvent) error {
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-f.ctx.Done():
			return f.ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return nil
}

func (f *fakeWatchStream) collected() []*gotdv1.JobEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*gotdv1.JobEvent(nil), f.events...)
}

func TestServePullRejectsInvalidLocator(t *testing.T) {
	root := serveForTest(t)
	c := dialForTest(t, root)
	ctx := context.Background()

	for name, locator := range map[string]string{
		"empty":    "",
		"oversize": strings.Repeat("a", maxLocatorChars+1),
	} {
		_, err := c.Pull(ctx, locator)
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%s locator: status = %v, want InvalidArgument", name, status.Code(err))
		}
	}
	list, err := c.ListJobs(ctx)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(list.GetJobs()) != 0 {
		t.Fatalf("invalid locators created %d jobs, want 0", len(list.GetJobs()))
	}
}

func TestServePullJobFailsOnMissingPointer(t *testing.T) {
	root, _ := serveForTestWithSources(t)
	c := dialForTest(t, root)

	reply, err := c.Pull(context.Background(), "file:"+filepath.Join(root, "missing.pointer"))
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if reply.GetJobId() == "" {
		t.Fatal("Pull returned an empty job id")
	}
	// The job runs and fails on the unresolvable locator: a failed fetch is
	// the job's own stable outcome, not a transport error.
	waitJobTerminal(t, c, reply.GetJobId(), gotdv1.JobState_JOB_STATE_FAILED,
		gotdv1.ErrorCode_ERROR_CODE_INTERNAL, "missing.pointer")
}

func TestServePublishJobFailsOnUnknownRepository(t *testing.T) {
	root, _ := serveForTestWithSources(t)
	c := dialForTest(t, root)

	reply, err := c.Publish(context.Background(), "got1notarealrepositoryid", "")
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	waitJobTerminal(t, c, reply.GetJobId(), gotdv1.JobState_JOB_STATE_FAILED,
		gotdv1.ErrorCode_ERROR_CODE_INTERNAL, "unknown repository")
}

func TestServePublishPointerOutRefusedLocally(t *testing.T) {
	root, _ := serveForTestWithSources(t)
	gitDir := publisherFixture(t, root, "repo", "demo")
	c := dialForTest(t, root)
	rec := mustAddRepository(t, c, gitDir)

	before, err := c.ListJobs(context.Background())
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	_, err = c.Publish(context.Background(), rec.GetRepositoryId(), "/tmp/pointer.json")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Publish with pointer_out: status = %v, want InvalidArgument", status.Code(err))
	}
	if !strings.Contains(err.Error(), "pointer regeneration requires the publisher checkout") {
		t.Fatalf("pointer_out error %q, want the publisher-checkout explanation", err)
	}
	after, err := c.ListJobs(context.Background())
	if err != nil {
		t.Fatalf("ListJobs after refusal: %v", err)
	}
	if len(after.GetJobs()) != len(before.GetJobs()) {
		t.Fatalf("refused publish created jobs (%d -> %d)", len(before.GetJobs()), len(after.GetJobs()))
	}
}

func TestRemotePublishPointerOutPermissionDenied(t *testing.T) {
	addr, caPath, creds := startRemoteDaemon(t)
	client := dialRemoteTLS(t, addr, caPath, creds)

	_, err := client.Publish(context.Background(), &gotdv1.PublishRequest{
		Header:       &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: "pointer-out-1"},
		RepositoryId: "got1whatever",
		PointerOut:   "/tmp/pointer.json",
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote Publish with pointer_out: status = %v, want PermissionDenied", status.Code(err))
	}
}

// TestServeJobLifecycleControl stages a deterministic queue with blocking
// bodies and drives Get/List/Cancel against it.
func TestServeJobLifecycleControl(t *testing.T) {
	srv := newJobTestServer(t)
	ctx := context.Background()

	release := make(chan struct{})
	b1, b2, queued := stageBlockedQueue(t, srv, release)
	assertQueuedJobLifecycle(t, srv, queued)

	for _, id := range []string{b1.ID, b2.ID} {
		cancelled, err := srv.CancelJob(ctx, &gotdv1.CancelJobRequest{Header: header(""), JobId: id})
		if err != nil {
			t.Fatalf("CancelJob(%s): %v", id, err)
		}
		assertJobReply(t, cancelled, gotdv1.JobState_JOB_STATE_CANCELLED,
			gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "job cancelled")
	}
	close(release)

	assertTerminalImmutable(t, srv, b1.ID, gotdv1.JobState_JOB_STATE_CANCELLED)
	assertNotFound(t, func() error {
		_, err := srv.GetJob(ctx, &gotdv1.GetJobRequest{Header: header(""), JobId: "job-none"})
		return err
	})
	assertNotFound(t, func() error {
		_, err := srv.CancelJob(ctx, &gotdv1.CancelJobRequest{Header: header(""), JobId: "job-none"})
		return err
	})
}

// stageBlockedQueue fills both worker slots with blocking jobs and returns
// them plus one job that stays queued until a slot frees. The queued job's
// body records any accidental execution.
func stageBlockedQueue(t *testing.T, srv *server, release chan struct{}) (b1, b2, queued *Job) {
	t.Helper()
	blockerBody := func(ctx context.Context, emit jobEmit) error {
		// A dispatched job reports its phase immediately: state RESOLVING is
		// the observable "running" signal (the proto has no RUNNING state).
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_RESOLVING, Phase: "hold"})
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var err error
	b1, err = srv.jobs.Submit("pull", "", blockerBody)
	if err != nil {
		t.Fatalf("submit blocker 1: %v", err)
	}
	b2, err = srv.jobs.Submit("pull", "", blockerBody)
	if err != nil {
		t.Fatalf("submit blocker 2: %v", err)
	}
	waitUntil(t, "blockers running", 2*time.Second, func() bool {
		s1, _ := srv.jobs.Get(b1.ID)
		s2, _ := srv.jobs.Get(b2.ID)
		return s1.GetState() == gotdv1.JobState_JOB_STATE_RESOLVING &&
			s2.GetState() == gotdv1.JobState_JOB_STATE_RESOLVING
	})
	ran := false
	queued, err = srv.jobs.Submit("pull", "", func(context.Context, jobEmit) error {
		ran = true
		return nil
	})
	if err != nil {
		t.Fatalf("submit queued job: %v", err)
	}
	t.Cleanup(func() {
		if ran {
			t.Error("cancelled queued job executed its body")
		}
	})
	return b1, b2, queued
}

// assertQueuedJobLifecycle checks the queued job's visibility and its
// cancel-before-start outcome.
func assertQueuedJobLifecycle(t *testing.T, srv *server, queued *Job) {
	t.Helper()
	known, err := srv.GetJob(context.Background(), &gotdv1.GetJobRequest{Header: header(""), JobId: queued.ID})
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if known.GetState() != gotdv1.JobState_JOB_STATE_QUEUED {
		t.Fatalf("queued job state = %v, want QUEUED", known.GetState())
	}
	list := assertListShowsJob(t, srv, queued.ID, gotdv1.JobState_JOB_STATE_QUEUED)
	if list[0].GetJobId() != queued.ID {
		t.Fatalf("ListJobs newest = %s, want the queued job %s", list[0].GetJobId(), queued.ID)
	}
	cancelled, err := srv.CancelJob(context.Background(),
		&gotdv1.CancelJobRequest{Header: header(""), JobId: queued.ID})
	if err != nil {
		t.Fatalf("CancelJob(queued): %v", err)
	}
	assertJobReply(t, cancelled, gotdv1.JobState_JOB_STATE_CANCELLED,
		gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "job cancelled before start")
}

func TestServeJobCompletionIsListed(t *testing.T) {
	srv := newJobTestServer(t)
	job, err := srv.jobs.Submit("publish", "", func(ctx context.Context, emit jobEmit) error {
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_VERIFYING, Phase: "verify"})
		return nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	select {
	case <-job.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("job never completed")
	}
	assertJobReply(t, mustGetJob(t, srv, job.ID), gotdv1.JobState_JOB_STATE_DONE,
		gotdv1.ErrorCode_ERROR_CODE_OK, "")
	assertListShowsJob(t, srv, job.ID, gotdv1.JobState_JOB_STATE_DONE)
}

func TestServeWatchJobStreamsAndResumes(t *testing.T) {
	srv := newJobTestServer(t)
	release := make(chan struct{})
	job := submitTwoPhaseJob(t, srv, release)

	stream, watchErr := watchJobAsync(t, srv, job.ID)
	waitUntil(t, "watcher sees the two progress events", 2*time.Second, func() bool {
		return len(stream.collected()) == 2
	})
	close(release)
	assertWatchEndsAtTerminal(t, watchErr, stream)
	assertWatchResume(t, srv, job.ID)
}

// submitTwoPhaseJob stages a job that emits two progress events and then
// blocks until release closes.
func submitTwoPhaseJob(t *testing.T, srv *server, release chan struct{}) *Job {
	t.Helper()
	job, err := srv.jobs.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_RESOLVING, Phase: "resolve"})
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_DOWNLOADING, Phase: "download"})
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return job
}

// watchJobAsync starts a WatchJob stream in the background and returns the
// stream handle plus its completion channel.
func watchJobAsync(t *testing.T, srv *server, jobID string) (*fakeWatchStream, chan error) {
	t.Helper()
	stream := &fakeWatchStream{ctx: context.Background()}
	watchErr := make(chan error, 1)
	go func() { watchErr <- srv.WatchJob(&gotdv1.WatchJobRequest{Header: header(""), JobId: jobID}, stream) }()
	return stream, watchErr
}

// assertWatchEndsAtTerminal waits for the watch stream to end and checks it
// carried the full history ending in the terminal event.
func assertWatchEndsAtTerminal(t *testing.T, watchErr chan error, stream *fakeWatchStream) {
	t.Helper()
	select {
	case err := <-watchErr:
		if err != nil {
			t.Fatalf("WatchJob: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WatchJob never ended at the terminal event")
	}
	events := stream.collected()
	if len(events) != 3 {
		t.Fatalf("watch saw %d events, want 3 (resolve, download, done)", len(events))
	}
	if events[2].GetState() != gotdv1.JobState_JOB_STATE_DONE || events[2].GetSequence() != 3 {
		t.Fatalf("final event = %+v, want DONE at sequence 3", events[2])
	}
}

// assertWatchResume reconnects after sequence 1 and expects only the later
// events, ending at the terminal one without duplicates.
func assertWatchResume(t *testing.T, srv *server, jobID string) {
	t.Helper()
	resume := &fakeWatchStream{ctx: context.Background()}
	err := srv.WatchJob(&gotdv1.WatchJobRequest{Header: header(""), JobId: jobID, AfterSequence: 1}, resume)
	if err != nil {
		t.Fatalf("WatchJob resume: %v", err)
	}
	rEvents := resume.collected()
	if len(rEvents) != 2 || rEvents[0].GetSequence() != 2 || rEvents[1].GetSequence() != 3 {
		t.Fatalf("resume saw %+v, want sequences 2 and 3", rEvents)
	}
}

func TestServeWatchJobUnknownJob(t *testing.T) {
	srv := newJobTestServer(t)
	err := srv.WatchJob(&gotdv1.WatchJobRequest{Header: header(""), JobId: "job-none"},
		&fakeWatchStream{ctx: context.Background()})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("WatchJob unknown: status = %v, want NotFound", status.Code(err))
	}
}

// TestServeWatchSlowClientDoesNotBlockJob proves the drop path (§9): a
// watcher stuck in Send never holds a job back, and the stream ends when the
// client's context ends.
func TestServeWatchSlowClientDoesNotBlockJob(t *testing.T) {
	srv := newJobTestServer(t)
	job, err := srv.jobs.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		for i := 0; i < 200; i++ {
			emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_DOWNLOADING})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	streamCtx, cancel := context.WithCancel(context.Background())
	stream := &fakeWatchStream{ctx: streamCtx, gate: make(chan struct{})}
	watchErr := make(chan error, 1)
	go func() { watchErr <- srv.WatchJob(&gotdv1.WatchJobRequest{Header: header(""), JobId: job.ID}, stream) }()

	waitUntil(t, "job finishes despite the stuck watcher", 5*time.Second, func() bool {
		reply, err := srv.jobs.Get(job.ID)
		return err == nil && reply.GetState() == gotdv1.JobState_JOB_STATE_DONE
	})
	cancel()
	select {
	case err := <-watchErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stuck watcher end: %v, want context Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stuck watcher never ended after client cancellation")
	}
}

func TestServeJobWorkItemsRunAfterQueue(t *testing.T) {
	srv := newJobTestServer(t)
	// Two quick jobs run to completion through the real dispatcher loop.
	for i := 0; i < 2; i++ {
		job, err := srv.jobs.Submit("pull", "", func(ctx context.Context, emit jobEmit) error { return nil })
		if err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
		select {
		case <-job.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("job %d never completed", i)
		}
	}
	list := srv.jobs.List()
	if len(list) < 2 {
		t.Fatalf("List returned %d jobs, want at least the 2 completed", len(list))
	}
	if list[0].GetState() != gotdv1.JobState_JOB_STATE_DONE {
		t.Fatalf("newest job state = %v, want DONE", list[0].GetState())
	}
}

// waitJobTerminal polls GetJob until the job is terminal and asserts its
// stable outcome.
func waitJobTerminal(t *testing.T, c *Client, id string,
	wantState gotdv1.JobState, wantCode gotdv1.ErrorCode, wantIn string,
) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var reply *gotdv1.JobReply
	for time.Now().Before(deadline) {
		r, err := c.GetJob(context.Background(), id)
		if err != nil {
			t.Fatalf("GetJob(%s): %v", id, err)
		}
		if isTerminalState(r.GetState()) {
			reply = r
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if reply == nil {
		t.Fatalf("job %s never reached a terminal state within 10s", id)
	}
	assertJobReply(t, reply, wantState, wantCode, wantIn)
}

func mustGetJob(t *testing.T, srv *server, id string) *gotdv1.JobReply {
	t.Helper()
	ctx := context.Background()
	reply, err := srv.GetJob(ctx, &gotdv1.GetJobRequest{Header: header(""), JobId: id})
	if err != nil {
		t.Fatalf("GetJob(%s): %v", id, err)
	}
	return reply
}

// assertListShowsJob returns the job list and asserts the job appears with
// the wanted state.
func assertListShowsJob(t *testing.T, srv *server, id string, state gotdv1.JobState) []*gotdv1.JobReply {
	t.Helper()
	list := srv.jobs.List()
	for _, r := range list {
		if r.GetJobId() == id {
			if r.GetState() != state {
				t.Fatalf("job %s listed as %v, want %v", id, r.GetState(), state)
			}
			return list
		}
	}
	t.Fatalf("job %s missing from List (%d jobs)", id, len(list))
	return nil
}

// assertJobReply checks one JobReply's state, code, and message content.
func assertJobReply(t *testing.T, r *gotdv1.JobReply, state gotdv1.JobState,
	code gotdv1.ErrorCode, messageContains string,
) {
	t.Helper()
	if r.GetState() != state {
		t.Fatalf("job state = %v, want %v (message %q)", r.GetState(), state, r.GetMessage())
	}
	if r.GetCode() != code {
		t.Fatalf("job code = %v, want %v", r.GetCode(), code)
	}
	if messageContains != "" && !strings.Contains(r.GetMessage(), messageContains) {
		t.Fatalf("job message %q, want it to contain %q", r.GetMessage(), messageContains)
	}
}

// assertTerminalImmutable re-reads a terminal job and asserts the state did
// not move.
func assertTerminalImmutable(t *testing.T, srv *server, id string, state gotdv1.JobState) {
	t.Helper()
	r := mustGetJob(t, srv, id)
	if r.GetState() != state {
		t.Fatalf("terminal job %s moved to %v, want it to stay %v", id, r.GetState(), state)
	}
}

func assertNotFound(t *testing.T, call func() error) {
	t.Helper()
	if err := call(); status.Code(err) != codes.NotFound {
		t.Fatalf("status = %v, want NotFound", status.Code(err))
	}
}
