// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package docsgen

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type terminalRecorder struct {
	root       string
	bin        string
	home       string
	global     string
	publisher  string
	author     string
	consumer   string
	checkout   string
	existing   string
	pubEnv     []string
	conEnv     []string
	events     []TerminalEvent
	running    map[*recordedProcess]bool
	repository string
	share      string
	peer       string
}

type terminalBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *terminalBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *terminalBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type recordedProcess struct {
	recorder *terminalRecorder
	command  *exec.Cmd
	event    TerminalEvent
	stdout   *terminalBuffer
	stderr   *terminalBuffer
	output   *terminalBuffer
	done     chan error
	index    int
	finished bool
}

func newTerminalRecorder(workDir, binDir string) (*terminalRecorder, error) {
	root, err := filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	bin, err := filepath.Abs(binDir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, fmt.Errorf("terminal recording work directory %s is not empty", root)
	}
	r := &terminalRecorder{
		root: root, bin: bin, home: filepath.Join(root, "home"), global: filepath.Join(root, "gitconfig"),
		publisher: filepath.Join(root, "publisher"), author: filepath.Join(root, "publisher-checkout"),
		consumer: filepath.Join(root, "consumer-root"), existing: filepath.Join(root, "existing"),
		running: make(map[*recordedProcess]bool),
	}
	for _, directory := range []string{r.home, r.publisher, r.consumer, r.existing} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return nil, err
		}
	}
	config := "[user]\n\tname = Documentation Publisher\n\temail = publisher@example.com\n"
	if err := os.WriteFile(r.global, []byte(config), 0o600); err != nil {
		return nil, err
	}
	r.pubEnv = recordingEnvironment(r, "publisher")
	r.conEnv = recordingEnvironment(r, "consumer")
	return r, nil
}

func recordingEnvironment(r *terminalRecorder, role string) []string {
	drop := []string{"GIT_AUTHOR_NAME=", "GIT_AUTHOR_EMAIL=", "GIT_COMMITTER_NAME=", "GIT_COMMITTER_EMAIL=", "GIT_CONFIG_GLOBAL=", "GIT_CONFIG_SYSTEM=", "HOME=", "GOT_CACHE=", "GOT_DAEMON_STATE_DIR="}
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
	path := r.bin + string(os.PathListSeparator) + os.Getenv("PATH")
	return append(base,
		"PATH="+path, "HOME="+r.home, "GIT_CONFIG_GLOBAL="+r.global, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GOT_DHT=off", "GOT_NO_TRACKER=1", "GOT_FETCH_TIMEOUT=90s",
		"GOT_CACHE="+filepath.Join(r.root, role+"-cache"),
		"GOT_DAEMON_STATE_DIR="+filepath.Join(r.root, role+"-state"),
	)
}

func (r *terminalRecorder) got() string { return filepath.Join(r.bin, executableName("got")) }
func executableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (r *terminalRecorder) run(env []string, id, title, role, directory string, expected int, name string, args ...string) error {
	argv := r.normalizeArgv(append([]string{executableBase(name)}, args...))
	event := TerminalEvent{ID: id, Title: title, Directory: role, Argv: argv, ExpectedStatus: expected}
	command := exec.Command(name, args...)
	command.Dir = directory
	command.Env = env
	var stdout, stderr, output bytes.Buffer
	command.Stdout = io.MultiWriter(&stdout, &output)
	command.Stderr = io.MultiWriter(&stderr, &output)
	err := command.Run()
	event.ExitStatus = command.ProcessState.ExitCode()
	event.Stdout = r.normalizePaths(stdout.String())
	event.Stderr = r.normalizePaths(stderr.String())
	event.Output = r.normalizePaths(output.String())
	r.events = append(r.events, event)
	if event.ExitStatus != expected {
		return fmt.Errorf("%s exited %d, expected %d:\n%s", id, event.ExitStatus, expected, event.Output)
	}
	if err != nil && expected == 0 {
		return fmt.Errorf("%s: %w", id, err)
	}
	return nil
}

func executableBase(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".exe")
}

func (r *terminalRecorder) start(env []string, id, title, role, directory string, name string, args ...string) (*recordedProcess, error) {
	p := &recordedProcess{
		recorder: r,
		event:    TerminalEvent{ID: id, Title: title, Directory: role, Argv: r.normalizeArgv(append([]string{executableBase(name)}, args...))},
		stdout:   &terminalBuffer{}, stderr: &terminalBuffer{}, output: &terminalBuffer{}, done: make(chan error, 1),
	}
	p.command = exec.Command(name, args...)
	p.command.Dir = directory
	p.command.Env = env
	p.command.Stdout = io.MultiWriter(p.stdout, p.output)
	p.command.Stderr = io.MultiWriter(p.stderr, p.output)
	if err := p.command.Start(); err != nil {
		return nil, err
	}
	p.index = len(r.events)
	r.events = append(r.events, TerminalEvent{})
	r.running[p] = true
	go func() { p.done <- p.command.Wait() }()
	return p, nil
}

func (p *recordedProcess) waitFor(text string) error {
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(p.output.String(), text) {
			return nil
		}
		select {
		case err := <-p.done:
			return fmt.Errorf("%s exited before printing %q: %v\n%s", p.event.ID, text, err, p.output.String())
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("%s never printed %q\n%s", p.event.ID, text, p.output.String())
}

func (p *recordedProcess) stop(expected int) error {
	if p.finished {
		return nil
	}
	if runtime.GOOS == "windows" {
		_ = p.command.Process.Kill()
	} else {
		_ = p.command.Process.Signal(os.Interrupt)
	}
	var waitErr error
	timedOut := false
	select {
	case waitErr = <-p.done:
	case <-time.After(30 * time.Second):
		_ = p.command.Process.Kill()
		<-p.done
		timedOut = true
	}
	p.finished = true
	delete(p.recorder.running, p)
	p.event.ExitStatus = p.command.ProcessState.ExitCode()
	p.event.ExpectedStatus = expected
	p.event.Stdout = p.recorder.normalizePaths(p.stdout.String())
	p.event.Stderr = p.recorder.normalizePaths(p.stderr.String())
	p.event.Output = p.recorder.normalizePaths(p.output.String())
	p.recorder.events[p.index] = p.event
	if timedOut {
		return fmt.Errorf("stop %s timed out", p.event.ID)
	}
	if waitErr != nil && expected == 0 {
		return fmt.Errorf("stop %s: %w\n%s", p.event.ID, waitErr, p.event.Output)
	}
	if p.event.ExitStatus != expected {
		return fmt.Errorf("%s exited %d, expected %d", p.event.ID, p.event.ExitStatus, expected)
	}
	return nil
}

func (r *terminalRecorder) cleanup() {
	for p := range r.running {
		_ = p.command.Process.Kill()
		p.finished = true
	}
	for _, env := range [][]string{r.pubEnv, r.conEnv} {
		command := exec.Command(r.got(), "daemon", "stop")
		command.Dir = r.root
		command.Env = env
		_, _ = command.CombinedOutput()
	}
}

func (r *terminalRecorder) normalizeArgv(argv []string) []string {
	normalized := make([]string, len(argv))
	for i, argument := range argv {
		normalized[i] = r.normalizePaths(argument)
	}
	return normalized
}

func (r *terminalRecorder) normalizePaths(text string) string {
	variants := []string{r.root}
	if resolved, err := filepath.EvalSymlinks(r.root); err == nil && resolved != r.root {
		variants = append(variants, resolved)
	}
	if strings.HasPrefix(r.root, "/tmp/") {
		variants = append(variants, "/private"+r.root)
	}
	sort.Slice(variants, func(i, j int) bool { return len(variants[i]) > len(variants[j]) })
	for _, root := range variants {
		text = strings.ReplaceAll(text, root, "/work")
	}
	return filepath.ToSlash(text)
}
