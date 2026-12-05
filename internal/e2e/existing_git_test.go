// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/got/internal/gittest"
)

func TestE2EExistingGitRepositoryWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withoutGit bool
	}{
		{name: "canonical engine"},
		{name: "built-in engine", withoutGit: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testExistingGitRepositoryWorkflow(t, tc.withoutGit) })
	}
}

type existingGitFixture struct {
	h            *harness
	repoDir      string
	pointer      string
	consumer     string
	publisherEnv []string
	consumerEnv  []string
	before       existingGitState
}

func testExistingGitRepositoryWorkflow(t *testing.T, withoutGit bool) {
	t.Helper()
	f := newExistingGitFixture(t, withoutGit)
	publisher := f.startPublisher(t)
	waitForExistingGitPublication(t, publisher)
	if out, err := f.h.gitWithEnv(f.consumerEnv, f.h.root, "clone", "got::"+f.pointer, f.consumer); err != nil {
		t.Fatalf("canonical git clone of existing repository: %v\n%s", err, out)
	}
	f.requireClone(t)
	requireExistingGitState(t, f.repoDir, f.before)
	publisher.kill()

	secondHead := gittest.Commit(t, f.repoDir, "second.txt", "second\n", "second Git commit")
	publisher = f.startPublisher(t)
	waitForExistingGitPublication(t, publisher)
	f.h.mustGitEnv(t, f.consumerEnv, f.consumer, "fetch", "origin")
	f.h.mustGitEnv(t, f.consumerEnv, f.consumer, "pull", "--ff-only")
	f.requirePulled(t, secondHead)
	f.requirePushRefused(t, secondHead)
}

func newExistingGitFixture(t *testing.T, withoutGit bool) *existingGitFixture {
	t.Helper()
	root := t.TempDir()
	repoDir := filepath.Join(root, "existing")
	gittest.InitWorktree(t, repoDir, "trunk")
	gittest.Git(t, repoDir, "checkout", "-b", "topic")
	gittest.Git(t, repoDir, "checkout", "trunk")
	gittest.Git(t, repoDir, "tag", "-a", "v1", "-m", "release")
	gittest.Git(t, repoDir, "remote", "add", "upstream", "https://example.invalid/upstream.git")
	gittest.Git(t, repoDir, "config", "gotDocs.preserved", "yes")
	if err := os.WriteFile(filepath.Join(repoDir, "untracked.txt"), []byte("leave me alone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &existingGitFixture{
		h:        &harness{t: t, root: root, repoDir: repoDir, cache: filepath.Join(root, "consumer-cache")},
		repoDir:  repoDir,
		pointer:  filepath.Join(repoDir, ".git", "got", "pointer.json"),
		consumer: filepath.Join(root, "consumer"),
		before:   captureExistingGitState(t, repoDir),
	}
	f.h.pointer = f.pointer
	f.publisherEnv = envWith((&harness{t: t, cache: filepath.Join(root, "publisher-cache")}).gitEnv(), "GOT_NO_TRACKER=1")
	if withoutGit {
		f.publisherEnv = gotOnlyEnv(filepath.Join(root, "publisher-cache"))
	}
	f.consumerEnv = f.h.gitEnv()
	for attempt := 1; attempt <= 2; attempt++ {
		out, err := runGotDir(t, f.publisherEnv, f.repoDir, "init")
		if err != nil {
			t.Fatalf("got init attempt %d: %v\n%s", attempt, err, out)
		}
		if !strings.Contains(out, "repository got1") {
			t.Fatalf("got init attempt %d output:\n%s", attempt, out)
		}
		requireExistingGitState(t, f.repoDir, f.before)
	}
	return f
}

func (f *existingGitFixture) startPublisher(t *testing.T) *process {
	t.Helper()
	return startProcessDir(t, f.publisherEnv, f.repoDir, filepath.Join(binaries, "got"),
		"publish", "--listen", "127.0.0.1:0", "--offline", "--no-tracker")
}

func waitForExistingGitPublication(t *testing.T, publisher *process) {
	t.Helper()
	if err := publisher.waitForOutput("serving; press ctrl-c to stop", 90*time.Second); err != nil {
		t.Fatalf("existing-Git publication: %v\n%s", err, publisher.output())
	}
}

func (f *existingGitFixture) requireClone(t *testing.T) {
	t.Helper()
	if branch := strings.TrimSpace(f.h.mustGit(f.consumer, "symbolic-ref", "--short", "HEAD")); branch != "trunk" {
		t.Fatalf("clone checked out %q, want the existing default branch trunk", branch)
	}
	for cloneRef, sourceRef := range map[string]string{
		"refs/tags/v1": "refs/tags/v1", "refs/remotes/origin/topic": "refs/heads/topic",
	} {
		want := strings.TrimSpace(gittest.Git(t, f.repoDir, "rev-parse", sourceRef))
		if got := strings.TrimSpace(f.h.mustGit(f.consumer, "rev-parse", cloneRef)); got != want {
			t.Fatalf("clone %s = %s, want %s", cloneRef, got, want)
		}
	}
	f.h.mustGit(f.consumer, "fsck", "--strict", "--no-dangling", "--no-progress")
}

func (f *existingGitFixture) requirePulled(t *testing.T, secondHead string) {
	t.Helper()
	if got := strings.TrimSpace(f.h.mustGit(f.consumer, "rev-parse", "HEAD")); got != secondHead {
		t.Fatalf("pulled HEAD = %s, want second Git commit %s", got, secondHead)
	}
	if _, err := os.Stat(filepath.Join(f.consumer, "second.txt")); err != nil {
		t.Fatalf("git pull did not materialise second.txt: %v", err)
	}
	f.h.mustGit(f.consumer, "fsck", "--strict", "--no-dangling", "--no-progress")
}

func (f *existingGitFixture) requirePushRefused(t *testing.T, publishedHead string) {
	t.Helper()
	gittest.Commit(t, f.consumer, "consumer.txt", "not a publisher\n", "consumer commit")
	push, err := f.h.gitWithEnv(f.consumerEnv, f.consumer, "push", "origin", "trunk")
	if err == nil {
		t.Fatalf("consumer push unexpectedly succeeded:\n%s", push)
	}
	if !strings.Contains(push, "read-only") && !strings.Contains(push, "needs a running daemon") {
		t.Fatalf("consumer push did not explain the keyed-write boundary:\n%s", push)
	}
	remote := "got::" + f.pointer
	if listing := f.h.mustGitEnv(t, f.consumerEnv, f.h.root, "ls-remote", remote, "refs/heads/trunk"); !strings.Contains(listing, publishedHead) {
		t.Fatalf("rejected push changed the remote:\n%s", listing)
	}
}

type existingGitState struct {
	config []byte
	refs   string
	status string
}

func captureExistingGitState(t *testing.T, repoDir string) existingGitState {
	t.Helper()
	config, err := os.ReadFile(filepath.Join(repoDir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	return existingGitState{
		config: config,
		refs:   gittest.Git(t, repoDir, "for-each-ref", "--format=%(refname) %(objectname)"),
		status: gittest.Git(t, repoDir, "status", "--porcelain"),
	}
}

func requireExistingGitState(t *testing.T, repoDir string, want existingGitState) {
	t.Helper()
	got := captureExistingGitState(t, repoDir)
	if !bytes.Equal(got.config, want.config) {
		t.Fatalf("got changed existing Git config:\n--- before\n%s\n--- after\n%s", want.config, got.config)
	}
	if got.refs != want.refs {
		t.Fatalf("got changed existing refs:\n--- before\n%s\n--- after\n%s", want.refs, got.refs)
	}
	if got.status != want.status {
		t.Fatalf("got changed existing worktree:\n--- before\n%s\n--- after\n%s", want.status, got.status)
	}
}
