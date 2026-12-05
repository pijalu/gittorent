// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestE2EDefaultCurrentDirectoryWorkflow(t *testing.T) {
	for _, engine := range []struct {
		name       string
		withoutGit bool
	}{
		{name: "canonical Git on PATH"},
		{name: "built-in engine without Git", withoutGit: true},
	} {
		t.Run(engine.name, func(t *testing.T) { testDefaultCurrentDirectoryWorkflow(t, engine.withoutGit) })
	}
}

func testDefaultCurrentDirectoryWorkflow(t *testing.T, withoutGit bool) {
	t.Helper()
	gitBinary, err := exec.LookPath("git")
	if err != nil {
		t.Skip("canonical Git is required to judge the resulting repository")
	}
	root := t.TempDir()
	publisher := filepath.Join(root, "publisher")
	consumers := filepath.Join(root, "consumers")
	for _, dir := range []string{publisher, consumers, filepath.Join(root, "home")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	global := filepath.Join(root, "global.gitconfig")
	if err := os.WriteFile(global, []byte("[user]\n\tname = Default Workflow\n\temail = default@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := binaries + string(os.PathListSeparator) + os.Getenv("PATH")
	if withoutGit {
		path = binaries
	}
	base := defaultWorkflowEnv(root, global, path)
	publisherEnv := envWith(base,
		"GOT_CACHE="+filepath.Join(root, "publisher-cache"),
		"GOT_DAEMON_STATE_DIR="+filepath.Join(root, "publisher-daemon"),
	)
	consumerEnv := envWith(base,
		"GOT_CACHE="+filepath.Join(root, "consumer-cache"),
		"GOT_DAEMON_STATE_DIR="+filepath.Join(root, "consumer-daemon"),
	)
	t.Cleanup(func() {
		_, _ = runGot(t, publisherEnv, "daemon", "stop")
		_, _ = runGot(t, consumerEnv, "daemon", "stop")
	})

	initialized := mustDefaultGot(t, publisherEnv, publisher, "init")
	repository := defaultOutputValue(initialized, "repository ")
	if !strings.HasPrefix(repository, "got1") {
		t.Fatalf("default init did not print a repository identity:\n%s", initialized)
	}
	if err := os.WriteFile(filepath.Join(publisher, "README.md"), []byte("# ordinary defaults\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustDefaultGot(t, publisherEnv, publisher, "add", "README.md")
	mustDefaultGot(t, publisherEnv, publisher, "commit", "-m", "first commit")
	nested := filepath.Join(publisher, "docs", "guide")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if status := mustDefaultGot(t, publisherEnv, nested, "status"); !strings.Contains(status, "working tree clean") {
		t.Fatalf("nested-directory discovery failed:\n%s", status)
	}

	verifyDefaultPublication(t, publisherEnv, consumerEnv, base, publisher, consumers, repository, gitBinary)
}

func verifyDefaultPublication(t *testing.T, publisherEnv, consumerEnv, base []string, publisher, consumers, repository, gitBinary string) {
	t.Helper()
	publication := startProcessDir(t, publisherEnv, publisher, filepath.Join(binaries, "got"), "publish")
	if err := publication.waitForOutput("serving; press ctrl-c to stop", 90*time.Second); err != nil {
		t.Fatalf("default got publish: %v\n%s", err, publication.output())
	}
	share := defaultOutputValue(publication.output(), "share ")
	if !strings.HasPrefix(share, "gotp1:") {
		t.Fatalf("default publish did not print a packed share token:\n%s", publication.output())
	}
	mustDefaultGot(t, consumerEnv, consumers, "clone", share)
	clone := filepath.Join(consumers, repository)
	if data, err := os.ReadFile(filepath.Join(clone, "README.md")); err != nil || !strings.Contains(string(data), "ordinary defaults") {
		t.Fatalf("inferred default clone %s: %v\n%s", clone, err, data)
	}
	if remote := mustDefaultGot(t, consumerEnv, clone, "remote"); !strings.Contains(remote, share) {
		t.Fatalf("clone did not retain the exact shared token:\n%s", remote)
	}
	mustDefaultGot(t, consumerEnv, clone, "pull")
	publication.kill()

	judge := exec.Command(gitBinary, "fsck", "--strict", "--no-dangling", "--no-progress")
	judge.Dir = clone
	judge.Env = base
	if output, err := judge.CombinedOutput(); err != nil {
		t.Fatalf("canonical fsck after default workflow: %v\n%s", err, output)
	}
}

func defaultWorkflowEnv(root, global, path string) []string {
	drop := []string{"GIT_AUTHOR_NAME=", "GIT_AUTHOR_EMAIL=", "GIT_COMMITTER_NAME=", "GIT_COMMITTER_EMAIL="}
	var base []string
	for _, entry := range os.Environ() {
		replaced := false
		for _, prefix := range drop {
			replaced = replaced || strings.HasPrefix(entry, prefix)
		}
		if !replaced {
			base = append(base, entry)
		}
	}
	return envWith(base,
		"PATH="+path, "HOME="+filepath.Join(root, "home"),
		"GIT_CONFIG_GLOBAL="+global, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GOT_DHT=off", "GOT_NO_TRACKER=1", "GOT_VERBOSE=0", "GOT_DEBUG=", "LC_ALL=C",
	)
}

func mustDefaultGot(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	out, err := runGotDir(t, env, dir, args...)
	if err != nil {
		t.Fatalf("got %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return out
}

func defaultOutputValue(output, prefix string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}
