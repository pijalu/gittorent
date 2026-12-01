// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gittest"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// pushFixture builds a real published repository inside root: a worktree with
// one commit, a signing key, and one completed publication whose pointer and
// publisher state live in the repo's got directory. It returns the git
// directory, the repository ID, and the publication result.
func pushFixture(t *testing.T, root, name string) (string, string) {
	t.Helper()
	worktree := root + "/" + name
	gittest.InitWorktree(t, worktree, "main")
	gitDir := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "--absolute-git-dir"))
	repoID, err := publish.Init(gitDir)
	if err != nil {
		t.Fatalf("publish.Init: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := publish.Publish(ctx, publish.Options{
		RepoPath: worktree,
		Now:      func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	return gitDir, repoID
}

// pktLines splits one side of a pkt-line exchange into its payload lines.
func pktLines(t *testing.T, data []byte) []string {
	t.Helper()
	var lines []string
	for rest := data; len(rest) > 0; {
		if len(rest) < 4 {
			t.Fatalf("truncated pkt-line %q", rest)
		}
		n := 0
		for _, c := range rest[:4] {
			n = n*16 + int(hexDigit(t, c))
		}
		if n == 0 {
			// flush-pkt: stop here; anything after a flush is a new section.
			rest = rest[4:]
			lines = append(lines, "")
			continue
		}
		if n < 4 || n > len(rest) {
			t.Fatalf("bad pkt-line length %d in %q", n, rest)
		}
		lines = append(lines, string(rest[4:n]))
		rest = rest[n:]
	}
	return lines
}

func hexDigit(t *testing.T, c byte) int {
	t.Helper()
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		t.Fatalf("bad pkt-line hex digit %q", c)
		return 0
	}
}

// advertisedRefs extracts "oid ref" entries from one advertisement section.
func advertisedRefs(t *testing.T, data []byte) (map[string]string, string) {
	t.Helper()
	refs := make(map[string]string)
	caps := ""
	lines := pktLines(t, data)
	for i, line := range lines {
		if line == "" {
			break
		}
		if i == 0 {
			if idx := strings.IndexByte(line, 0); idx >= 0 {
				caps = line[idx+1:]
				line = line[:idx]
			}
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		refs[parts[1]] = parts[0]
	}
	return refs, caps
}

// TestReceivePackAdvertisesPublishedRefs opens a push session against a
// daemon-seeded publisher repository and requires the first stream event to
// carry the Git ref advertisement with the capabilities we enforce.
func TestReceivePackAdvertisesPublishedRefs(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	addSource(t, c, gitDir)
	awaitTorrents(t, c, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := c.ReceivePack(ctx)
	if err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	if err := stream.Send(&gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Header{
		Header: &gotdv1.ReceiveHeader{
			Header:       &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: "push-session-1"},
			RepositoryId: repoID,
		},
	}}); err != nil {
		t.Fatalf("send header: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("CloseSend: %v", err)
	}
	ev, err := stream.Recv()
	if err != nil {
		t.Fatalf("first event: %v", err)
	}
	data, ok := ev.Payload.(*gotdv1.ReceiveEvent_Data)
	if !ok {
		t.Fatalf("first event = %+v, want advertisement data", ev)
	}
	refs, caps := advertisedRefs(t, data.Data)
	want, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if refs["refs/heads/main"] != want.HeadOID {
		t.Fatalf("advertised refs/heads/main = %q, want %q (caps %q)", refs["refs/heads/main"], want.HeadOID, caps)
	}
	for _, need := range []string{"report-status", "side-band-64k", "atomic", "object-format=sha1"} {
		if !strings.Contains(caps, need) {
			t.Fatalf("advertisement caps %q lack %q", caps, need)
		}
	}
	if strings.Contains(caps, "delete-refs") {
		t.Fatalf("default policy must not advertise delete-refs; caps = %q", caps)
	}
}

// readAllEvents drains a ReceivePack stream, collecting data bytes and the
// terminal status.
type receivedSession struct {
	data    bytes.Buffer
	status  *gotdv1.ReceiveStatus
	errText string
}

func collectSession(t *testing.T, stream gotdv1.Publisher_ReceivePackClient) *receivedSession {
	t.Helper()
	s := &receivedSession{}
	for {
		ev, err := stream.Recv()
		if err != nil {
			s.errText = err.Error()
			return s
		}
		switch p := ev.Payload.(type) {
		case *gotdv1.ReceiveEvent_Data:
			s.data.Write(p.Data)
		case *gotdv1.ReceiveEvent_Status:
			s.status = p.Status
			return s
		}
	}
}

// pktWriter accumulates client-side pkt-line frames.
type pktWriter struct{ buf bytes.Buffer }

func (w *pktWriter) line(s string) {
	w.buf.WriteString(toPkt(s))
}

func (w *pktWriter) flush() {
	w.buf.WriteString("0000")
}

func toPkt(s string) string {
	n := len(s) + 4
	return fmtPktLen(n) + s
}

func fmtPktLen(n int) string {
	const hex = "0123456789abcdef"
	return string([]byte{
		hex[(n>>12)&0xf], hex[(n>>8)&0xf], hex[(n>>4)&0xf], hex[n&0xf],
	})
}

// bufioReader exposes accumulated bytes as a reader (unused import guard).
var _ = bufio.NewReader
