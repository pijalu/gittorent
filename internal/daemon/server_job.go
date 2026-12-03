// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pijalu/gittorent/internal/fetch"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/source"
	"github.com/pijalu/gittorent/internal/trackerlist"
)

// The job RPCs (plan/daemon.md §9): Pull and Publish are scheduled daemon
// work with bounded concurrency; Get/List/Cancel/Watch observe and steer it.
// Terminal job states are immutable, and watch streams end at the terminal
// event so clients never guess when a job finished.

// Job kinds named in status output and job listings.
const (
	kindPull    = "pull"
	kindPublish = "publish"
)

// maxLocatorChars is the locator length bound the Pull RPC enforces. Beyond
// it, a locator is garbage (a paste gone wrong), not input.
const maxLocatorChars = 4096

// callerIsRemote reports whether this call arrived through the remote TLS
// plane (§6): remote callers get stronger refusals where a local answer
// would leak server-local paths.
func callerIsRemote(ctx context.Context) bool {
	_, ok := ctx.Value(remoteUserKey{}).(remoteUser)
	return ok
}

// Pull schedules one daemon-local fetch/verify/materialize job for one
// locator (§3). It never mutates a caller checkout: the materialized mirror
// lives in the daemon's own cache, and verified artifacts keep seeding.
func (s *server) Pull(ctx context.Context, req *gotdv1.PullRequest) (*gotdv1.JobReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.isStopping() {
		return nil, status.Error(codes.Unavailable, "daemon is draining")
	}
	locator := req.GetLocator()
	if locator == "" {
		return nil, status.Error(codes.InvalidArgument,
			"pull needs a locator: a pointer file, a link, a torrent file, or a repository id")
	}
	if len(locator) > maxLocatorChars {
		return nil, status.Errorf(codes.InvalidArgument,
			"locator is too long (%d > %d characters)", len(locator), maxLocatorChars)
	}
	job, err := s.jobs.Submit(kindPull, req.GetHeader().GetIdempotencyKey(), s.pullBody(locator))
	if err != nil {
		return nil, err
	}
	return job.snapshot(), nil
}

// pullBody runs one fetch into the daemon's own cache and keeps the verified
// artifacts seeding afterwards. Progress is reported in daemon phases, never
// in caller-local paths.
func (s *server) pullBody(locator string) jobBody {
	timeout := fetch.TimeoutFromEnv(0)
	return func(ctx context.Context, emit jobEmit) error {
		// A daemon job uses the daemon's actual startup set, not a second
		// environment-derived default; an explicit nil also preserves --no-tracker.
		ctx = trackerlist.WithTiers(ctx, s.trackers)
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_RESOLVING, Phase: "resolving locator"})
		src, err := source.For(locator, s.cacheRoot, timeout, nil)
		if err != nil {
			return fmt.Errorf("resolve locator: %w", err)
		}
		defer fetch.CloseSource(src)
		res, err := fetch.Fetch(ctx, fetch.Options{
			CacheDir: s.cacheRoot,
			Source:   src,
			Peers:    source.PeersOf(locator),
			Timeout:  timeout,
		})
		if err != nil {
			return fmt.Errorf("fetch %s: %w", locator, err)
		}
		defer res.Close()
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_MATERIALIZING, Phase: "registering verified cache"})
		rec, err := s.reg.AddPath(s.cacheRoot)
		if err != nil {
			return err
		}
		return s.seedRecord(rec)
	}
}

// Publish stages, verifies, and resumes publication of one registered source
// as a daemon job, then leaves its seeds registered after the caller exits.
// It never creates a new publication: publishing new content is `got
// publish` inside the publisher checkout.
func (s *server) Publish(ctx context.Context, req *gotdv1.PublishRequest) (*gotdv1.JobReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	if s.isStopping() {
		return nil, status.Error(codes.Unavailable, "daemon is draining")
	}
	if req.GetPointerOut() != "" {
		// Pointer regeneration writes into the publisher checkout, which a
		// control-plane call has no business doing (§10).
		if callerIsRemote(ctx) {
			return nil, status.Error(codes.PermissionDenied,
				"pointer regeneration requires the publisher checkout, which a remote caller cannot reach")
		}
		return nil, status.Error(codes.InvalidArgument,
			"pointer regeneration requires the publisher checkout; run `got publish` there")
	}
	id := req.GetRepositoryId()
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "publish needs a repository id")
	}
	job, err := s.jobs.Submit(kindPublish, req.GetHeader().GetIdempotencyKey(), s.publishBody(id))
	if err != nil {
		return nil, err
	}
	return job.snapshot(), nil
}

// publishBody re-verifies one registered source and re-seeds everything it
// offers, so an interrupted publication resumes seeding daemon-side.
func (s *server) publishBody(id string) jobBody {
	return func(ctx context.Context, emit jobEmit) error {
		rec, ok := s.reg.Get(id)
		if !ok {
			return fmt.Errorf("unknown repository %s", id)
		}
		emit(JobUpdate{State: gotdv1.JobState_JOB_STATE_VERIFYING, Phase: "verifying source"})
		if _, _, err := s.sourceTorrents(&rec); err != nil {
			return err
		}
		return s.seedRecord(&rec)
	}
}

// GetJob reports one job's reply.
func (s *server) GetJob(ctx context.Context, req *gotdv1.GetJobRequest) (*gotdv1.JobReply, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reply, err := s.jobs.Get(req.GetJobId())
	if err != nil {
		return nil, err
	}
	return reply, nil
}

// ListJobs lists the retained jobs, newest first.
func (s *server) ListJobs(ctx context.Context, req *gotdv1.ListJobsRequest) (*gotdv1.ListJobsReply, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &gotdv1.ListJobsReply{Jobs: s.jobs.List()}, nil
}

// CancelJob cancels one job: queued jobs never run, running jobs are
// cancelled through their context, and terminal jobs report their immutable
// state.
func (s *server) CancelJob(ctx context.Context, req *gotdv1.CancelJobRequest) (*gotdv1.JobReply, error) {
	if err := checkVersion(req.GetHeader()); err != nil {
		return nil, err
	}
	reply, err := s.jobs.Cancel(req.GetJobId())
	if err != nil {
		return nil, err
	}
	return reply, nil
}

// WatchJob streams one job's progress events until its terminal event.
// History replay is bounded by the job's ring; a client that fell behind
// reconnects with after_sequence instead of the job buffering for it.
func (s *server) WatchJob(req *gotdv1.WatchJobRequest, stream gotdv1.Daemon_WatchJobServer) error {
	if err := stream.Context().Err(); err != nil {
		return err
	}
	return s.jobs.Watch(stream.Context(), req.GetJobId(), req.GetAfterSequence(), stream.Send)
}
