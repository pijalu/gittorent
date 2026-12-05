// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/got/internal/gotd/v1"
)

func tinyJobManager() *jobManager {
	return newJobManager(jobLimits{
		MaxActive:    2,
		MaxQueued:    4,
		RingCap:      128,
		WatcherBuf:   8,
		KeysCap:      16,
		TerminalKeep: 8,
	})
}

func TestJobManagerSubmitCompletes(t *testing.T) {
	m := tinyJobManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_RESOLVING, Phase: "resolve"})
		return nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if job.ID == "" {
		t.Fatal("job has no id")
	}
	select {
	case <-job.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("job never finished")
	}
	got, err := m.Get(job.ID)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if got.GetState() != gotdv1.JobState_JOB_STATE_DONE {
		t.Fatalf("terminal state %s, want DONE", got.GetState())
	}
	// Terminal states are immutable (§9): cancelling a done job changes
	// nothing.
	reply, err := m.Cancel(job.ID)
	if err != nil {
		t.Fatalf("cancel of a done job: %v", err)
	}
	if reply.GetState() != gotdv1.JobState_JOB_STATE_DONE {
		t.Fatalf("cancel mutated a terminal job: %s", reply.GetState())
	}
}

func TestJobManagerSameKeyReturnsSameJob(t *testing.T) {
	m := tinyJobManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	release := make(chan struct{})
	first, err := m.Submit("publish", "key-1", func(ctx context.Context, emit jobEmit) error {
		<-release
		return nil
	})
	if err != nil {
		t.Fatalf("first submit: %v", err)
	}
	again, err := m.Submit("publish", "key-1", func(ctx context.Context, emit jobEmit) error {
		return errors.New("second run must never execute")
	})
	if err != nil {
		t.Fatalf("duplicate submit: %v", err)
	}
	if again.ID != first.ID {
		t.Fatalf("same key produced jobs %s and %s", first.ID, again.ID)
	}
	close(release)
	select {
	case <-first.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("job never finished")
	}
}

func TestJobManagerQueueSaturation(t *testing.T) {
	m := newJobManager(jobLimits{MaxActive: 1, MaxQueued: 1, RingCap: 16, WatcherBuf: 4, KeysCap: 16, TerminalKeep: 4})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	release := make(chan struct{})
	// The blocker occupies the only worker slot, so the dispatcher has no
	// free capacity and everything else genuinely queues.
	blocker, err := m.Submit("pull", "blocker", func(ctx context.Context, emit jobEmit) error {
		<-release
		return nil
	})
	if err != nil {
		t.Fatalf("blocker submit: %v", err)
	}
	// Wait until the blocker actually holds the only worker slot. An empty
	// pending list alone can also mean the dispatcher has not run yet.
	deadline := time.Now().Add(5 * time.Second)
	for !blocker.isRunning() {
		if time.Now().After(deadline) {
			t.Fatal("blocker never acquired the worker slot")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// The queue holds exactly one job.
	queued, err := m.Submit("pull", "b", func(ctx context.Context, emit jobEmit) error { return nil })
	if err != nil {
		t.Fatalf("queued submit: %v", err)
	}
	// Let the dispatcher wait for the occupied worker. The waiting job must
	// still count against MaxQueued; this ordering previously failed on Windows.
	runtime.Gosched()
	// The queue is full: backpressure is an explicit error (§9).
	_, err = m.Submit("pull", "c", func(ctx context.Context, emit jobEmit) error { return nil })
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("queue overflow: %v, want ResourceExhausted", err)
	}

	close(release)
	<-blocker.Done()
	<-queued.Done()
	// Freed capacity admits new work again.
	job, err := m.Submit("pull", "d", func(ctx context.Context, emit jobEmit) error { return nil })
	if err != nil {
		t.Fatalf("submit after drain: %v", err)
	}
	<-job.Done()
}

func TestJobManagerCancelRunning(t *testing.T) {
	m := tinyJobManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	started := make(chan struct{})
	job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-started
	reply, err := m.Cancel(job.ID)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if reply.GetState() != gotdv1.JobState_JOB_STATE_CANCELLED {
		// The cancel races the handler's return; wait for the terminal
		// transition and re-read.
		select {
		case <-job.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("cancel never landed")
		}
		final, err := m.Get(job.ID)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if final.GetState() != gotdv1.JobState_JOB_STATE_CANCELLED {
			t.Fatalf("cancelled job ended %s", final.GetState())
		}
	}
}

func TestJobManagerCancelQueued(t *testing.T) {
	m := newJobManager(jobLimits{MaxActive: 1, MaxQueued: 4, RingCap: 16, WatcherBuf: 4, KeysCap: 16, TerminalKeep: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	release := make(chan struct{})
	active, err := m.Submit("pull", "a", func(ctx context.Context, emit jobEmit) error {
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan struct{})
	queued, err := m.Submit("pull", "b", func(ctx context.Context, emit jobEmit) error {
		close(ran)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cancel(queued.ID); err != nil {
		t.Fatalf("cancel queued: %v", err)
	}
	close(release)
	<-active.Done()

	select {
	case <-ran:
		t.Fatal("cancelled queued job still executed")
	case <-time.After(200 * time.Millisecond):
	}
	final, err := m.Get(queued.ID)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if final.GetState() != gotdv1.JobState_JOB_STATE_CANCELLED {
		t.Fatalf("queued job ended %s, want CANCELLED", final.GetState())
	}
}

func TestJobManagerFailedJobKeepsStableError(t *testing.T) {
	m := tinyJobManager()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_DOWNLOADING, Phase: "fetch"})
		return errors.New("locator did not resolve")
	})
	if err != nil {
		t.Fatal(err)
	}
	<-job.Done()
	reply, err := m.Get(job.ID)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if reply.GetState() != gotdv1.JobState_JOB_STATE_FAILED {
		t.Fatalf("failed job ended %s", reply.GetState())
	}
	if reply.GetMessage() == "" {
		t.Fatal("terminal failure lost its stable message")
	}
}

func TestJobManagerEventsRingAndResume(t *testing.T) {
	m := newJobManager(jobLimits{MaxActive: 2, MaxQueued: 4, RingCap: 16, WatcherBuf: 64, KeysCap: 16, TerminalKeep: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		for i := 0; i < 300; i++ {
			emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_DOWNLOADING, Phase: "chunk", VerifiedBytes: int64(i)})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-job.Done()

	// The history is bounded: a reconnecting client never replays all 300
	// events, only the retained tail (§8).
	m.mu.Lock()
	jobRef := m.jobs[job.ID]
	m.mu.Unlock()
	events := jobRef.replay(0)
	if len(events) == 0 || len(events) > 17 {
		t.Fatalf("history not bounded: %d events", len(events))
	}
	// A watcher resuming from a mid-history sequence gets only later events.
	resumed := jobRef.replay(events[0].Sequence)
	if len(resumed) != len(events)-1 {
		t.Fatalf("resume replayed %d events, want %d", len(resumed), len(events)-1)
	}

	// A live watcher over a finished job receives the retained tail ending in
	// the terminal event, then the stream ends.
	var seen []*gotdv1.JobEvent
	err = m.Watch(context.Background(), job.ID, 0, func(ev *gotdv1.JobEvent) error {
		seen = append(seen, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("watch finished job: %v", err)
	}
	if len(seen) == 0 || seen[len(seen)-1].GetState() != gotdv1.JobState_JOB_STATE_DONE {
		t.Fatalf("watch did not end at the terminal event: %d", len(seen))
	}

	// Unknown jobs are a clean NotFound.
	if _, err := m.Get("missing"); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown job: %v, want NotFound", err)
	}
	if err := m.Watch(context.Background(), "missing", 0, func(*gotdv1.JobEvent) error { return nil }); status.Code(err) != codes.NotFound {
		t.Fatalf("watch unknown: %v, want NotFound", err)
	}
}

func TestJobManagerSlowWatcherDropped(t *testing.T) {
	m := newJobManager(jobLimits{MaxActive: 2, MaxQueued: 4, RingCap: 128, WatcherBuf: 2, KeysCap: 16, TerminalKeep: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error {
		for i := 0; i < 200; i++ {
			emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_DOWNLOADING, Phase: "chunk"})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The watcher reads nothing: the manager must drop it instead of
	// blocking the job on a stuck subscriber (§9).
	_ = m.Watch(context.Background(), job.ID, 0, func(*gotdv1.JobEvent) error {
		time.Sleep(5 * time.Millisecond)
		return nil
	})
	select {
	case <-job.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("job blocked on a stuck watcher")
	}
}

func TestJobManagerTerminalRetentionBounded(t *testing.T) {
	m := newJobManager(jobLimits{MaxActive: 4, MaxQueued: 64, RingCap: 4, WatcherBuf: 4, KeysCap: 8, TerminalKeep: 5})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Serve(ctx)

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		job, err := m.Submit("pull", "", func(ctx context.Context, emit jobEmit) error { return nil })
		if err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
		go func(j *Job) {
			defer wg.Done()
			<-j.Done()
		}(job)
	}
	wg.Wait()

	// Pruning lands after the last Done closes (run() prunes once the worker
	// slot is freed), so give the manager a beat to enforce the bound.
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		count := len(m.jobs)
		m.mu.Unlock()
		if count <= 5 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal jobs not pruned: %d retained", count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
