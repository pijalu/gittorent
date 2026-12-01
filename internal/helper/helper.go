// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package helper implements the Git remote-helper protocol for got remotes.
//
// It is transport-independent: the loop reads commands from an io.Reader and
// writes replies to an io.Writer, so it can be tested without spawning a
// process. The one subtle part is `connect git-upload-pack`: after the helper
// prints its blank acknowledgement, Git expects the helper to pass its own
// stdin, byte for byte, to the child. That means the *unread remainder* of the
// buffered reader first, then the raw file descriptor.
package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/pijalu/gittorent/internal/daemon"
	"github.com/pijalu/gittorent/internal/fetch"
	"github.com/pijalu/gittorent/internal/gitx"
	"github.com/pijalu/gittorent/internal/source"
	"github.com/pijalu/gittorent/internal/swarm"
)

// ErrReadOnly reports an attempted push. got repositories are public and
// read-only in this release.
var ErrReadOnly = errors.New("got repositories are read-only: git push is not supported")

// ErrRemoteEndpoint reports a helper invocation that carries a remote daemon
// endpoint: the helper's ordinary fetch works on the shared local verified
// mirror, so remote-state administration is refused with a remedy instead of
// silently downloading around it (plan/daemon.md §7).
var ErrRemoteEndpoint = errors.New("git-remote-got works on the local verified mirror")

// ErrUnsupportedCommand reports a helper command this build does not implement.
var ErrUnsupportedCommand = errors.New("unsupported remote helper command")

// Options configures the helper loop.
type Options struct {
	// Stdin is the command stream from Git.
	Stdin io.Reader
	// Stdout carries capability and connect replies.
	Stdout io.Writer
	// CacheRoot is the repository cache root (GOT_CACHE or the default).
	CacheRoot string
	// Timeout bounds one fetch run.
	Timeout time.Duration
}

// Serve runs the remote-helper loop for one Git invocation. The url argument is
// the remote URL with the "got::" prefix removed.
func Serve(ctx context.Context, url string, opts Options) error {
	// A remote daemon endpoint administers remote state, and the helper's
	// fetch is a local operation on the shared verified mirror: refuse the
	// combination with the remedy instead of silently downloading directly
	// (plan/daemon.md §7). GOT_NO_DAEMON=1 beside the endpoint is the
	// documented escape hatch and keeps the direct path.
	if endpoint, bypassed := daemon.RemoteEndpointRequest(); endpoint != "" && !bypassed {
		return fmt.Errorf("%w: GOT_DAEMON_ENDPOINT=%s names a remote daemon; unset the endpoint or set GOT_NO_DAEMON=1 to fetch locally", ErrRemoteEndpoint, endpoint)
	}
	in := bufio.NewReader(opts.Stdin)
	out := bufio.NewWriter(opts.Stdout)
	for {
		line, err := readCommand(in)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		done, err := handleCommand(ctx, url, line, in, out, opts)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

// readCommand reads one command line, treating EOF as termination.
func readCommand(in *bufio.Reader) (string, error) {
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// handleCommand dispatches one helper command. It reports whether the loop must
// stop because the connection was handed to a child process.
func handleCommand(ctx context.Context, url, line string, in *bufio.Reader, out *bufio.Writer, opts Options) (bool, error) {
	switch {
	case line == "capabilities":
		return false, writeFlush(out, "option\nconnect\n\n")
	case strings.HasPrefix(line, "option "):
		// Accept and ignore every option Git probes for; got has no optional
		// behaviour that depends on them.
		return false, writeFlush(out, "ok\n")
	case line == "connect git-upload-pack":
		return true, connect(ctx, url, in, out, opts)
	case line == "connect git-receive-pack":
		return true, fmt.Errorf("%w (%s)", ErrReadOnly, url)
	case line == "":
		return true, nil
	default:
		return true, fmt.Errorf("%w: %q", ErrUnsupportedCommand, line)
	}
}

// connect fetches and verifies the mirror, acknowledges, then hands the streams
// to `git upload-pack`.
//
// The fetch run keeps serving the chunks it verified for as long as the clone
// runs, and advertises them through the same DHT node that found them: a clone is
// a contribution, not a pure download (§9.6). Discovery never becomes a
// verification step, so this only affects who can ask this process for bytes.
func connect(ctx context.Context, url string, in *bufio.Reader, out *bufio.Writer, opts Options) error {
	source, err := sourceFor(url, opts.CacheRoot, opts.Timeout)
	if err != nil {
		return err
	}
	result, err := fetch.Fetch(ctx, fetch.Options{
		CacheDir: opts.CacheRoot,
		Source:   source,
		Peers:    swarm.FromEnv(),
		Announce: announcerFor(source),
		Warn:     warnStderr,
		Timeout:  opts.Timeout,
	})
	if err != nil {
		return err
	}
	defer result.Close()
	defer fetch.CloseSource(source)
	if err := writeFlush(out, "\n"); err != nil {
		return err
	}
	runner, err := gitx.New(ctx)
	if err != nil {
		return err
	}
	// Buffered remainder first: Git has already piped its request into our
	// stdin, so the descriptor alone would lose those bytes.
	stdin := io.MultiReader(in, os.Stdin)
	return runner.UploadPack(ctx, result.MirrorDir, stdin, os.Stdout, os.Stderr)
}

// announcerFor exposes a source's announce capability, when it has one. A pointer
// or magnet has no DHT node of its own, so it simply does not announce.
func announcerFor(source fetch.Source) swarm.Announcer {
	announcer, ok := source.(swarm.Announcer)
	if !ok {
		return nil
	}
	return announcer
}

// warnStderr writes one degraded-discovery line to stderr; stdout belongs to the
// Git protocol and must never carry a warning.
func warnStderr(line string) {
	fmt.Fprintf(os.Stderr, "got: %s\n", line)
}

// sourceFor maps a remote URL to a resolver. The locator forms and their meaning
// live in internal/source, because `got pull` resolves the same origin URL from
// the CLI and the two must not drift apart.
func sourceFor(url, cacheRoot string, timeout time.Duration) (fetch.Source, error) {
	return source.For(url, cacheRoot, timeout, warnStderr)
}

func writeFlush(out *bufio.Writer, s string) error {
	if _, err := io.WriteString(out, s); err != nil {
		return fmt.Errorf("write helper reply: %w", err)
	}
	if err := out.Flush(); err != nil {
		return fmt.Errorf("flush helper reply: %w", err)
	}
	return nil
}
