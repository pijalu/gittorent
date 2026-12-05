// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/got/internal/gittest"
	"github.com/pijalu/got/internal/publish"
)

// binaries holds the built got binaries shared by all e2e tests.
var binaries string

// moduleRoot is the repository root relative to this package directory.
const moduleRoot = "../.."

func TestMain(m *testing.M) {
	// Tests never announce temporary repositories to the public default list.
	// Tracker tests override this explicitly with their loopback configuration.
	_ = os.Setenv("GOT_NO_TRACKER", "1")
	dir, err := os.MkdirTemp("", "got-e2e-bin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create binary directory:", err)
		os.Exit(1)
	}
	for _, cmd := range []string{"got", "git-remote-got"} {
		build := exec.Command("go", "build", "-o", filepath.Join(dir, cmd), "./cmd/"+cmd)
		build.Dir = moduleRoot
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build %s: %v\n%s", cmd, err, out)
			os.RemoveAll(dir)
			os.Exit(1)
		}
	}
	binaries = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// harness is one e2e test's private source repository, cache and pointer.
type harness struct {
	t       *testing.T
	root    string
	repoDir string
	cache   string
	pointer string
	torrent string
	pubKey  string
	result  *publish.Result
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	h := &harness{
		t:       t,
		root:    root,
		repoDir: filepath.Join(root, "source"),
		cache:   filepath.Join(root, "cache"),
		pointer: filepath.Join(root, "pointer.json"),
		torrent: filepath.Join(root, "publication.torrent"),
	}
	gittest.InitWorktree(t, h.repoDir, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, h.repoDir, "rev-parse", "--absolute-git-dir"))
	repoID, err := publish.Init(gitDir)
	if err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	h.pubKey = repoID
	return h
}

// publish publishes the current ref state and returns the running seeder.
func (h *harness) publish() *publish.Result {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath:    h.repoDir,
		PointerPath: h.pointer,
		TorrentPath: h.torrent,
		// The suite runs on one machine, so the seeder pins loopback: the
		// address a wildcard bind would probe for (primary outbound, UPnP)
		// depends on the LAN around the test, which adds minutes of router
		// chatter and makes peer lists vary between runs.
		ListenAddr: "127.0.0.1:0",
		Now:        func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		h.t.Fatalf("publish: %v", err)
	}
	h.result = result
	h.t.Cleanup(result.Seeder.Close)
	return result
}

// gitEnv is the environment a git client needs to reach a got remote.
//
// Discovery is off by default: the suite publishes in-process on loopback, where no DHT can
// advertise anything, and a name lookup that reaches the public routers would only add
// minutes of waiting before the pinned locator answers. A test that exercises discovery
// asks for it with envWith.
//
// GOT_NO_DAEMON keeps the suite direct: a clone or pull that quietly started the per-user
// daemon would register this test's temporary cache with the developer's real daemon state
// and leave a process behind after the test ends. The daemon's own end-to-end coverage
// (daemon, push and remote tests) starts daemons against explicit state roots instead.
func (h *harness) gitEnv() []string {
	return append(os.Environ(),
		"PATH="+binaries+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GOT_CACHE="+h.cache,
		"GOT_DHT=off",
		"GOT_NO_DAEMON=1",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
}

// envWith adds variables to base, replacing any previous value for the same key so the
// child process never sees a duplicate that depends on which copy its libc reads first.
func envWith(base []string, pairs ...string) []string {
	replaced := make(map[string]struct{}, len(pairs))
	for _, pair := range pairs {
		if i := strings.IndexByte(pair, '='); i > 0 {
			replaced[pair[:i]] = struct{}{}
		}
	}
	kept := make([]string, 0, len(base)+len(pairs))
	for _, entry := range base {
		if i := strings.IndexByte(entry, '='); i > 0 {
			if _, drop := replaced[entry[:i]]; drop {
				continue
			}
		}
		kept = append(kept, entry)
	}
	return append(kept, pairs...)
}

// git runs a real git command in dir and returns combined output.
func (h *harness) git(dir string, args ...string) (string, error) {
	h.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = h.gitEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// mustGit runs git and fails the test on error.
func (h *harness) mustGit(dir string, args ...string) string {
	out, err := h.git(dir, args...)
	if err != nil {
		h.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// mustGitEnv is mustGit with an explicit environment, for git calls whose
// helper child needs a bounded fetch (GOT_FETCH_TIMEOUT) or other settings the
// shared gitEnv does not carry.
func (h *harness) mustGitEnv(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// remote is the got:: URL for this harness's pointer.
func (h *harness) remote() string {
	return "got::" + h.pointer
}

// lockedBuffer collects subprocess output safely while the process is running.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// process is a subprocess started by a test, with its output captured.
type process struct {
	t      *testing.T
	cmd    *exec.Cmd
	buf    *lockedBuffer
	done   chan error
	waited bool
}

// startProcess runs a command in the background and captures combined output.
func startProcess(t *testing.T, env []string, name string, args ...string) *process {
	t.Helper()
	return startProcessDir(t, env, "", name, args...)
}

func startProcessDir(t *testing.T, env []string, dir, name string, args ...string) *process {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	cmd.Env = env
	buf := &lockedBuffer{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", filepath.Base(name), err)
	}
	p := &process{t: t, cmd: cmd, buf: buf, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if !p.waited && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	return p
}

// output returns everything the process has written so far.
func (p *process) output() string { return p.buf.String() }

// wait blocks until the process exits, failing the test on timeout.
func (p *process) wait() error {
	p.t.Helper()
	select {
	case err := <-p.done:
		p.waited = true
		return err
	case <-time.After(3 * time.Minute):
		_ = p.cmd.Process.Kill()
		return fmt.Errorf("process %s timed out", filepath.Base(p.cmd.Path))
	}
}

// waitForSequence waits until the pointer names at least the given sequence.
func (h *harness) waitForSequence(sequence int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(h.pointer)
		if err == nil && strings.Contains(string(data), fmt.Sprintf(`"sequence":%d`, sequence)) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("pointer did not reach sequence %d within %s", sequence, timeout)
}

// kill stops a background process (a seeder that has to go away mid-test) and
// waits for it, so the test's ports and files are released before the next step.
func (p *process) kill() {
	p.t.Helper()
	if p.waited {
		return
	}
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
		p.waited = true
	case <-time.After(30 * time.Second):
		p.t.Fatalf("process %s did not stop after kill", filepath.Base(p.cmd.Path))
	}
}

// waitForOutput waits until the process output contains the given substring.
func (p *process) waitForOutput(want string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(p.output(), want) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("%s never printed %q", filepath.Base(p.cmd.Path), want)
}
