// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// The `got daemon jobs` rendering keeps its promises: states read as words,
// failures repeat the daemon's cause, and a running job names the command
// that follows it.

func TestJobStateWordCoversEveryState(t *testing.T) {
	cases := map[gotdv1.JobState]string{
		gotdv1.JobState_JOB_STATE_QUEUED:        "queued",
		gotdv1.JobState_JOB_STATE_RESOLVING:     "resolving",
		gotdv1.JobState_JOB_STATE_DOWNLOADING:   "downloading",
		gotdv1.JobState_JOB_STATE_VERIFYING:     "verifying",
		gotdv1.JobState_JOB_STATE_MATERIALIZING: "materializing",
		gotdv1.JobState_JOB_STATE_DONE:          "done",
		gotdv1.JobState_JOB_STATE_FAILED:        "failed",
		gotdv1.JobState_JOB_STATE_CANCELLED:     "cancelled",
		gotdv1.JobState_JOB_STATE_UNSPECIFIED:   "unknown",
	}
	for state, want := range cases {
		if got := jobStateWord(state); got != want {
			t.Fatalf("jobStateWord(%v) = %q, want %q", state, got, want)
		}
	}
}

func TestJobShowRenderingIsActionable(t *testing.T) {
	failed := &gotdv1.JobReply{
		JobId:   "job-2",
		State:   gotdv1.JobState_JOB_STATE_FAILED,
		Code:    gotdv1.ErrorCode_ERROR_CODE_INTERNAL,
		Message: "fetch got1x: no route to peer",
	}
	if suffix := jobMessageSuffix(failed); !strings.Contains(suffix, "no route to peer") {
		t.Fatalf("failed job suffix %q, want the daemon's cause", suffix)
	}
	if suffix := jobMessageSuffix(&gotdv1.JobReply{JobId: "job-3"}); suffix != "" {
		t.Fatalf("quiet job suffix = %q, want empty", suffix)
	}
}

func TestJobEventLineCarriesProgress(t *testing.T) {
	ev := &gotdv1.JobEvent{
		Sequence:      4,
		State:         gotdv1.JobState_JOB_STATE_DOWNLOADING,
		Phase:         "chunks",
		VerifiedBytes: 1536,
		TotalBytes:    2048,
		PeerCount:     2,
	}
	line := jobEventLine(ev)
	for _, want := range []string{"[4]", "downloading", "chunks", "1.5KiB/2.0KiB", "2 peer(s)"} {
		if !strings.Contains(line, want) {
			t.Fatalf("event line %q misses %q", line, want)
		}
	}
	plain := jobEventLine(&gotdv1.JobEvent{Sequence: 1, State: gotdv1.JobState_JOB_STATE_RESOLVING})
	if plain != "[1] resolving" {
		t.Fatalf("plain event line = %q, want \"[1] resolving\"", plain)
	}
}

func TestHumanBytesRendersSizes(t *testing.T) {
	cases := map[int64]string{
		0:           "0B",
		999:         "999B",
		1024:        "1.0KiB",
		1536:        "1.5KiB",
		1048576 * 5: "5.0MiB",
	}
	for n, want := range cases {
		if got := humanBytes(n); got != want {
			t.Fatalf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
