// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"strings"
	"testing"
)

// TestCLIJobsCommands drives the real binary through the job-control
// surface: list on a quiet daemon, and unknown-job refusals for show, cancel,
// and watch. Actual job submission goes through got pull/publish (M24.3 e2e);
// here the contract under test is the CLI plumbing (§9).
func TestCLIJobsCommands(t *testing.T) {
	bin := buildGot(t)
	root := stateDirForTest(t)
	gitDir := startDaemonWithPublisher(t, bin, root)
	// One stop-and-wait cleanup: the drain must finish before TempDir removal.
	stopDaemonFunc(t, root, func() {
		if out, err := runGot(t, bin, root, "daemon", "stop"); err != nil {
			t.Errorf("daemon stop: %v\n%s", err, out)
		}
	})
	if _, err := runGot(t, bin, root, "daemon", "repo", "add", gitDir); err != nil {
		t.Fatalf("repo add: %v", err)
	}

	assertJobsListQuiet(t, bin, root)
	assertJobsUnknownRefusals(t, bin, root)
	assertJobsUsageErrors(t, bin, root)
}

// assertJobsListQuiet checks list output on a daemon with no job history.
func assertJobsListQuiet(t *testing.T, bin, root string) {
	t.Helper()
	out, err := runGot(t, bin, root, "daemon", "jobs", "list")
	if err != nil {
		t.Fatalf("jobs list: %v\n%s", err, out)
	}
	if !strings.Contains(out, "no jobs") {
		t.Fatalf("jobs list output %q, want the quiet-daemon line", out)
	}
	out, err = runGot(t, bin, root, "daemon", "jobs", "list", "--json")
	if err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("jobs list --json: %v\n%s", err, out)
	}
	if !strings.Contains(out, "null") && !strings.Contains(out, "job-") {
		t.Fatalf("jobs list --json output %q is neither empty nor a job list", out)
	}
}

// assertJobsUnknownRefusals proves show/cancel/watch fail cleanly on an id
// the daemon does not know.
func assertJobsUnknownRefusals(t *testing.T, bin, root string) {
	t.Helper()
	for _, sub := range []string{"show", "cancel", "watch"} {
		out, err := runGot(t, bin, root, "daemon", "jobs", sub, "job-deadbeef")
		if err == nil || !strings.Contains(out, "no such job") {
			t.Fatalf("jobs %s unknown id: err=%v\n%s", sub, err, out)
		}
	}
}

// assertJobsUsageErrors proves missing arguments are usage errors.
func assertJobsUsageErrors(t *testing.T, bin, root string) {
	t.Helper()
	if _, err := runGot(t, bin, root, "daemon", "jobs"); err == nil {
		t.Fatal("bare `got daemon jobs` must be a usage error")
	}
	if _, err := runGot(t, bin, root, "daemon", "jobs", "show"); err == nil {
		t.Fatal("`got daemon jobs show` without an id must be a usage error")
	}
}
