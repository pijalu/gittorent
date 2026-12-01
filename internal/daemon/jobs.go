// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// The job manager is the daemon's scheduler (plan/daemon.md §9): bounded
// active and queued work, explicit backpressure, immutable terminal states,
// bounded per-job history with reconnectable watch streams, and cancellation
// that releases work without deleting verified content.

// JobUpdate is one progress transition a job body reports.
type JobUpdate struct {
	State         gotdv1.JobState
	Phase         string
	VerifiedBytes int64
	TotalBytes    int64
	PeerCount     int32
	Rate          float64
}

// jobEmit reports one progress transition.
type jobEmit func(JobUpdate)

// jobBody is the work one job performs.
type jobBody func(ctx context.Context, emit jobEmit) error

// jobLimits bounds the scheduler. Every limit is finite (§9): no unbounded
// queue, history, or subscriber list exists.
type jobLimits struct {
	MaxActive    int
	MaxQueued    int
	RingCap      int
	WatcherBuf   int
	KeysCap      int
	TerminalKeep int
}

// defaultJobLimits are the production bounds; tests use tighter ones.
var defaultJobLimits = jobLimits{
	MaxActive:    2,
	MaxQueued:    256,
	RingCap:      128,
	WatcherBuf:   64,
	KeysCap:      1024,
	TerminalKeep: 128,
}

// jobEvent is one recorded progress event with its per-job sequence number.
type jobEvent struct {
	seq int64
	ev  *gotdv1.JobEvent
}

// watcher is one live stream subscriber.
type watcher struct {
	ch chan *gotdv1.JobEvent
}

// Job is one scheduled unit of daemon work. Terminal states are immutable
// and set exactly once (§9).
type Job struct {
	ID   string
	Kind string
	body jobBody

	mu       sync.Mutex
	state    gotdv1.JobState
	code     gotdv1.ErrorCode
	message  string
	seq      int64
	ring     []jobEvent
	watch    map[*watcher]struct{}
	running  bool
	terminal bool
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	ringCap  int
}

// Done closes when the job reaches an immutable terminal state.
func (j *Job) Done() <-chan struct{} { return j.done }

// snapshot renders the wire reply for one job.
func (j *Job) snapshot() *gotdv1.JobReply {
	j.mu.Lock()
	defer j.mu.Unlock()
	code := gotdv1.ErrorCode_ERROR_CODE_OK
	if j.terminal && j.state == gotdv1.JobState_JOB_STATE_FAILED ||
		j.terminal && j.state == gotdv1.JobState_JOB_STATE_CANCELLED {
		code = j.code
	}
	return &gotdv1.JobReply{
		Code:    code,
		JobId:   j.ID,
		State:   j.state,
		Message: j.message,
	}
}

func (j *Job) isTerminal() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.terminal
}

// isRunning reports whether the job holds a worker slot right now.
func (j *Job) isRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running
}

// setTerminal moves the job into its immutable terminal state exactly once:
// the terminal event joins the ring, live watchers get it non-blockingly,
// and Done closes.
func (j *Job) setTerminal(state gotdv1.JobState, code gotdv1.ErrorCode, message string) {
	j.mu.Lock()
	if j.terminal {
		j.mu.Unlock()
		return
	}
	j.terminal = true
	j.state = state
	j.code = code
	j.message = message
	terminal := &gotdv1.JobEvent{
		JobId:    j.ID,
		Sequence: j.seq + 1,
		State:    state,
		Code:     code,
		Message:  message,
	}
	j.seq = terminal.Sequence
	j.ring = j.appendLocked(jobEvent{seq: terminal.Sequence, ev: terminal})
	for w := range j.watch {
		select {
		case w.ch <- terminal:
		default:
			// A stuck watcher misses the terminal event; its stream ends
			// through Done instead of blocking this transition.
		}
	}
	j.mu.Unlock()
	close(j.done)
}

// appendLocked records one event, trimming the ring to its bound.
func (j *Job) appendLocked(e jobEvent) []jobEvent {
	ring := append(j.ring, e)
	if len(ring) > j.ringCap {
		ring = ring[len(ring)-j.ringCap:]
	}
	return ring
}

// record appends one progress event and fans it out to live watchers
// without ever blocking on them.
func (j *Job) record(u JobUpdate) {
	j.mu.Lock()
	if j.terminal {
		j.mu.Unlock()
		return
	}
	j.state = u.State
	ev := &gotdv1.JobEvent{
		JobId:         j.ID,
		Sequence:      j.seq + 1,
		State:         u.State,
		Phase:         u.Phase,
		VerifiedBytes: u.VerifiedBytes,
		TotalBytes:    u.TotalBytes,
		PeerCount:     u.PeerCount,
		Rate:          u.Rate,
	}
	j.seq = ev.Sequence
	j.ring = j.appendLocked(jobEvent{seq: ev.Sequence, ev: ev})
	for w := range j.watch {
		select {
		case w.ch <- ev:
		default:
			// The subscriber fell behind: events drop, and its client
			// reconnects with after_sequence (§8) instead of the job
			// buffering unbounded history for it.
		}
	}
	j.mu.Unlock()
}

// replay re-reads the retained events after the given sequence.
func (j *Job) replay(after int64) []*gotdv1.JobEvent {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.eventsAfterLocked(after)
}

// eventsAfterLocked lists the retained events after the given sequence. The
// caller holds the job's mutex.
func (j *Job) eventsAfterLocked(after int64) []*gotdv1.JobEvent {
	out := make([]*gotdv1.JobEvent, 0, len(j.ring))
	for _, e := range j.ring {
		if e.seq > after {
			out = append(out, e.ev)
		}
	}
	return out
}

// sendAll streams one batch of events to a watcher.
func sendAll(events []*gotdv1.JobEvent, send func(*gotdv1.JobEvent) error) error {
	for _, ev := range events {
		if err := send(ev); err != nil {
			return err
		}
	}
	return nil
}

// jobManager schedules named repository jobs (§9). One dispatcher goroutine
// owns worker-slot acquisition; queued jobs wait in a bounded pending list,
// not as unbounded goroutines.
type jobManager struct {
	limits     jobLimits
	worker     chan struct{}
	dispatchCh chan struct{}

	mu       sync.Mutex
	jobs     map[string]*Job
	order    []string // insertion order, for bounded retention
	pending  []*Job
	keys     map[string]string
	keyOrder []string
	ids      uint64
}

func newJobManager(limits jobLimits) *jobManager {
	return &jobManager{
		limits:     limits,
		worker:     make(chan struct{}, limits.MaxActive),
		dispatchCh: make(chan struct{}, 1),
		jobs:       make(map[string]*Job),
		keys:       make(map[string]string),
	}
}

// queuedCount reports the current queue depth (for tests and status).
func (m *jobManager) queuedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// Counts reports the live scheduler gauges for status output: jobs holding
// worker slots and jobs still waiting in the queue.
func (m *jobManager) Counts() (active, queued int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.order {
		if j := m.jobs[id]; j != nil && j.isRunning() {
			active++
		}
	}
	for _, p := range m.pending {
		if !p.isTerminal() {
			queued++
		}
	}
	return active, queued
}

// Submit schedules one job body. With an idempotency key, a repeated
// submission returns the same job instead of doing the work twice (§9).
// Queue saturation is an explicit ResourceExhausted error, never silent
// drop or unbounded growth.
func (m *jobManager) Submit(kind, key string, run jobBody) (*Job, error) {
	m.mu.Lock()
	if key != "" {
		if id, ok := m.keys[m.keyID(kind, key)]; ok {
			j := m.jobs[id]
			m.mu.Unlock()
			if j == nil {
				return nil, status.Error(codes.Internal, "idempotent job vanished")
			}
			return j, nil
		}
	}
	if len(m.pending) >= m.limits.MaxQueued {
		// Capture the depth under the lock: the Errorf arguments evaluate
		// after Unlock, and reading m.pending there would race the
		// dispatcher.
		queued := len(m.pending)
		m.mu.Unlock()
		return nil, status.Errorf(codes.ResourceExhausted,
			"job queue is full (%d queued); retry after the daemon drains work", queued)
	}
	m.ids++
	job := m.newJobLocked(fmt.Sprintf("job-%08x", m.ids), kind, run)
	m.jobs[job.ID] = job
	m.order = append(m.order, job.ID)
	if key != "" {
		m.rememberKeyLocked(m.keyID(kind, key), job.ID)
	}
	m.pending = append(m.pending, job)
	m.mu.Unlock()

	m.signal()
	return job, nil
}

func (m *jobManager) newJobLocked(id, kind string, run jobBody) *Job {
	ctx, cancel := context.WithCancel(context.Background())
	return &Job{
		ID:      id,
		Kind:    kind,
		body:    run,
		state:   gotdv1.JobState_JOB_STATE_QUEUED,
		watch:   make(map[*watcher]struct{}),
		ctx:     ctx,
		cancel:  cancel,
		done:    make(chan struct{}),
		ringCap: m.limits.RingCap,
	}
}

func (m *jobManager) keyID(kind, key string) string { return kind + "\x00" + key }

// rememberKeyLocked stores one submission key, evicting the oldest beyond
// the bound.
func (m *jobManager) rememberKeyLocked(k, id string) {
	m.keys[k] = id
	m.keyOrder = append(m.keyOrder, k)
	for len(m.keyOrder) > m.limits.KeysCap {
		oldest := m.keyOrder[0]
		m.keyOrder = m.keyOrder[1:]
		delete(m.keys, oldest)
	}
}

func (m *jobManager) signal() {
	select {
	case m.dispatchCh <- struct{}{}:
	default:
	}
}

// Serve dispatches queued jobs into the bounded worker slots until ctx ends.
// One goroutine acquires slots, so no goroutine exists per queued job (§9).
func (m *jobManager) Serve(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			m.shutdown()
			return
		case <-m.dispatchCh:
			if m.dispatchAll(ctx) {
				return
			}
		}
	}
}

// dispatchAll drains the queue into free worker slots. It reports whether
// the dispatcher must stop because the context ended mid-acquire: then the
// popped job is cancelled and everything still queued is shut down (§9).
func (m *jobManager) dispatchAll(ctx context.Context) bool {
	for {
		job := m.popNext()
		if job == nil {
			return false
		}
		select {
		case m.worker <- struct{}{}:
		case <-ctx.Done():
			job.cancel()
			job.setTerminal(gotdv1.JobState_JOB_STATE_CANCELLED,
				gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "daemon stopping")
			m.shutdown()
			return true
		}
		if job.isTerminal() {
			<-m.worker
			continue
		}
		go m.run(job)
	}
}

// shutdown cancels every job that has not reached a terminal state.
func (m *jobManager) shutdown() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.jobs))
	for id := range m.jobs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.mu.Lock()
		job := m.jobs[id]
		m.mu.Unlock()
		if job == nil || job.isTerminal() {
			continue
		}
		job.cancel()
		job.setTerminal(gotdv1.JobState_JOB_STATE_CANCELLED,
			gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "daemon stopping")
	}
}

// popNext removes the oldest non-terminal queued job.
func (m *jobManager) popNext() *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, job := range m.pending {
		if !job.isTerminal() {
			m.pending = append(m.pending[:i], m.pending[i+1:]...)
			return job
		}
	}
	m.pending = nil
	return nil
}

// run executes one dispatched job: it owns a worker slot for its lifetime,
// records the terminal transition, frees the slot, and prunes retention.
func (m *jobManager) run(job *Job) {
	job.mu.Lock()
	job.running = true
	job.mu.Unlock()

	runErr := job.body(job.ctx, func(u JobUpdate) { job.record(u) })

	switch {
	case job.isTerminal():
		// Cancelled while queued or by the shutdown path: terminal already.
	case errors.Is(job.ctx.Err(), context.Canceled):
		job.setTerminal(gotdv1.JobState_JOB_STATE_CANCELLED,
			gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "job cancelled")
	case runErr != nil:
		job.setTerminal(gotdv1.JobState_JOB_STATE_FAILED,
			gotdv1.ErrorCode_ERROR_CODE_INTERNAL, runErr.Error())
	default:
		job.setTerminal(gotdv1.JobState_JOB_STATE_DONE, gotdv1.ErrorCode_ERROR_CODE_OK, "")
	}

	<-m.worker
	m.mu.Lock()
	m.pruneLocked()
	m.mu.Unlock()
}

// pruneLocked drops the oldest terminal jobs beyond the retention bound.
// Queued and active jobs are never pruned.
func (m *jobManager) pruneLocked() {
	terminal := 0
	for i := len(m.order) - 1; i >= 0; i-- {
		j := m.jobs[m.order[i]]
		if j == nil {
			m.order = append(m.order[:i], m.order[i+1:]...)
			continue
		}
		if !j.isTerminal() {
			continue
		}
		terminal++
		if terminal > m.limits.TerminalKeep {
			delete(m.jobs, m.order[i])
			m.order = append(m.order[:i], m.order[i+1:]...)
		}
	}
}

// Get returns one job's reply; unknown ids are NotFound.
func (m *jobManager) Get(id string) (*gotdv1.JobReply, error) {
	m.mu.Lock()
	job := m.jobs[id]
	m.mu.Unlock()
	if job == nil {
		return nil, status.Errorf(codes.NotFound, "no such job %s", id)
	}
	return job.snapshot(), nil
}

// List returns the retained jobs, newest first.
func (m *jobManager) List() []*gotdv1.JobReply {
	m.mu.Lock()
	jobs := make([]*Job, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if j := m.jobs[m.order[i]]; j != nil {
			jobs = append(jobs, j)
		}
	}
	m.mu.Unlock()
	out := make([]*gotdv1.JobReply, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.snapshot())
	}
	return out
}

// Cancel cancels one job: queued jobs never run, running jobs are cancelled
// through their context, and terminal jobs report their immutable state (§9).
func (m *jobManager) Cancel(id string) (*gotdv1.JobReply, error) {
	m.mu.Lock()
	job := m.jobs[id]
	m.mu.Unlock()
	if job == nil {
		return nil, status.Errorf(codes.NotFound, "no such job %s", id)
	}
	if job.isTerminal() {
		return job.snapshot(), nil
	}
	job.mu.Lock()
	running := job.running
	job.mu.Unlock()
	if !running {
		// Still queued: it must never execute. Remove it from the pending
		// list (popNext skips it either way) and terminate it in place.
		m.mu.Lock()
		for i, p := range m.pending {
			if p == job {
				m.pending = append(m.pending[:i], m.pending[i+1:]...)
				break
			}
		}
		m.mu.Unlock()
		job.cancel()
		job.setTerminal(gotdv1.JobState_JOB_STATE_CANCELLED,
			gotdv1.ErrorCode_ERROR_CODE_CANCELLED, "job cancelled before start")
		return job.snapshot(), nil
	}
	job.cancel()
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		return nil, status.Error(codes.DeadlineExceeded, "job did not acknowledge cancellation")
	}
	return job.snapshot(), nil
}

// Watch streams one job's events from after the given sequence and ends at
// the terminal event. The ring snapshot and the subscription happen under
// one hold of the job's lock, so an event can never fall between "replayed"
// and "subscribed"; history replay is bounded by the ring, and a watcher
// that cannot keep up misses events and reconnects with after_sequence
// instead of making the job buffer for it (§8, §9).
func (m *jobManager) Watch(ctx context.Context, id string, after int64, send func(*gotdv1.JobEvent) error) error {
	m.mu.Lock()
	job := m.jobs[id]
	m.mu.Unlock()
	if job == nil {
		return status.Errorf(codes.NotFound, "no such job %s", id)
	}
	w := &watcher{ch: make(chan *gotdv1.JobEvent, m.limits.WatcherBuf)}

	job.mu.Lock()
	if job.terminal {
		history := job.eventsAfterLocked(after)
		job.mu.Unlock()
		return sendAll(history, send)
	}
	job.watch[w] = struct{}{}
	history := job.eventsAfterLocked(after)
	job.mu.Unlock()
	defer removeWatcher(job, w)

	if err := sendAll(history, send); err != nil {
		return err
	}
	return watchEvents(ctx, job, w, lastAfter(history, after), send)
}

// watchEvents streams live events until the terminal state, the stream
// context ends, or the job's done channel closes the replay gap (§8).
func watchEvents(ctx context.Context, job *Job, w *watcher, last int64, send func(*gotdv1.JobEvent) error) error {
	for {
		select {
		case ev := <-w.ch:
			if err := send(ev); err != nil {
				return err
			}
			if ev.GetSequence() > last {
				last = ev.GetSequence()
			}
			if isTerminalState(ev.GetState()) {
				return nil
			}
		case <-job.done:
			// The terminal transition raced the channel: the ring replay
			// fills the gap without duplicating what was already sent.
			return sendAll(job.replay(last), send)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// lastAfter reports the last sequence a watcher has already seen.
func lastAfter(history []*gotdv1.JobEvent, after int64) int64 {
	if len(history) > 0 {
		return history[len(history)-1].Sequence
	}
	return after
}

// removeWatcher detaches one subscriber from its job.
func removeWatcher(job *Job, w *watcher) {
	job.mu.Lock()
	delete(job.watch, w)
	job.mu.Unlock()
}

func isTerminalState(s gotdv1.JobState) bool {
	return s == gotdv1.JobState_JOB_STATE_DONE ||
		s == gotdv1.JobState_JOB_STATE_FAILED ||
		s == gotdv1.JobState_JOB_STATE_CANCELLED
}

// JobIsTerminal reports whether a wire job state is immutable. Clients use
// it to decide when a job can no longer change its outcome.
func JobIsTerminal(s gotdv1.JobState) bool { return isTerminalState(s) }
