// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/gitproto"
	"github.com/pijalu/gittorent/internal/gittest"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/publish"
	"github.com/pijalu/gittorent/internal/state"
)

// pushFixture builds a real published repository inside root: a worktree with
// one commit, a signing key, and one completed publication whose pointer and
// publisher state live in the repo's got directory. It returns the git
// directory and the repository ID.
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
	result, err := publish.Publish(ctx, publish.Options{
		RepoPath: worktree,
		Now:      func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	// The seeder keeps the chunk pack files open; release it so temporary
	// directories can be removed (Windows refuses to unlink open files).
	t.Cleanup(result.Seeder.Close)
	return gitDir, repoID
}

// hexDigits is the pkt-line length alphabet.
const hexDigits = "0123456789abcdef"

// pktEncode frames one payload line, ensuring the trailing newline.
func pktEncode(line string) string {
	if line != "" && line[len(line)-1] != '\n' {
		line += "\n"
	}
	n := len(line) + 4
	return string([]byte{
		hexDigits[(n>>12)&0xf], hexDigits[(n>>8)&0xf], hexDigits[(n>>4)&0xf], hexDigits[n&0xf],
	}) + line
}

// pktLines splits one side of a pkt-line exchange into its payload lines,
// keeping flush-pkts as empty entries.
func pktLines(t *testing.T, data []byte) []string {
	t.Helper()
	var lines []string
	for rest := data; len(rest) > 0; {
		if len(rest) < 4 {
			t.Fatalf("truncated pkt-line %q", rest)
		}
		n := 0
		for i := 0; i < 4; i++ {
			c := rest[i]
			switch {
			case c >= '0' && c <= '9':
				n = n*16 + int(c-'0')
			case c >= 'a' && c <= 'f':
				n = n*16 + int(c-'a') + 10
			default:
				t.Fatalf("bad pkt-line hex digit %q in %q", c, rest)
			}
		}
		if n == 0 {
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

// advertisedRefs extracts "oid ref" entries and the capability line from one
// advertisement section.
func advertisedRefs(t *testing.T, data []byte) (map[string]string, string) {
	t.Helper()
	refs := make(map[string]string)
	caps := ""
	for i, line := range pktLines(t, data) {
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

// buildClientPack writes a real Git pack for revs into outPath using
// pack-objects with --revs reading the revision arguments from stdin, the
// way send-pack builds a push pack.
func buildClientPack(t *testing.T, env []string, repoDir string, revs []string, outPath string) []byte {
	return buildClientPackArgs(t, env, repoDir, revs, nil, outPath)
}

// buildClientPackArgs is buildClientPack with extra pack-objects arguments;
// --thin models Git's default send-pack behavior of deltaing against objects
// it assumes the receiver already has.
func buildClientPackArgs(t *testing.T, env []string, repoDir string, revs []string, extra []string, outPath string) []byte {
	t.Helper()
	args := append([]string{"pack-objects", "--revs", "--stdout", "-q"}, extra...)
	cmd := gittest.Command(t, repoDir, args...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(strings.Join(revs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v\n%s", err, out)
	}
	if err := os.WriteFile(outPath, out, 0o644); err != nil {
		t.Fatalf("write pack: %v", err)
	}
	return out
}

// pushClient mimics `git send-pack` against the daemon's publisher service:
// header, capability negotiation, commands, flush, pack, flush.
type pushClient struct {
	t         *testing.T
	stream    gotdv1.Publisher_ReceivePackClient
	data      bytes.Buffer
	status    *gotdv1.ReceiveStatus
	sideErr   string // an ng reason line, when the push is refused per-ref
	unpackErr string // the unpack line's reason, when present
	reported  map[string]string
}

func newPushClient(t *testing.T, stream gotdv1.Publisher_ReceivePackClient) *pushClient {
	return &pushClient{t: t, stream: stream, reported: make(map[string]string)}
}

func (p *pushClient) send(data []byte) {
	p.t.Helper()
	if err := p.stream.Send(&gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Data{Data: data}}); err != nil {
		p.t.Fatalf("send frame: %v", err)
	}
}

// header opens the session for one repository and drains the advertisement,
// returning its refs and capability line.
func (p *pushClient) header(repoID string) (map[string]string, string) {
	p.t.Helper()
	frame := &gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Header{Header: &gotdv1.ReceiveHeader{
		Header:       &gotdv1.RequestHeader{Protocol: ProtocolVersion, IdempotencyKey: "push-" + repoID},
		RepositoryId: repoID,
	}}}
	if err := p.stream.Send(frame); err != nil {
		p.t.Fatalf("send header: %v", err)
	}
	ev, err := p.stream.Recv()
	if err != nil {
		p.t.Fatalf("advertisement: %v", err)
	}
	data, ok := ev.Payload.(*gotdv1.ReceiveEvent_Data)
	if !ok {
		p.t.Fatalf("first event = %T, want advertisement data", ev.Payload)
	}
	p.data.Write(data.Data)
	return advertisedRefs(p.t, data.Data)
}

// commands sends the command section: one pkt-line per ref with the client's
// chosen capabilities on the first line, then flush.
func (p *pushClient) commands(cmds []string, caps string) {
	p.t.Helper()
	var b strings.Builder
	for i, cmd := range cmds {
		if i == 0 {
			cmd += "\x00" + caps
		}
		b.WriteString(pktEncode(cmd))
	}
	b.WriteString(gitproto.Flush())
	p.send([]byte(b.String()))
}

// pack streams the pack bytes and closes the client's send side: Git
// delimits the pack by the client closing, so there is no trailing flush.
func (p *pushClient) pack(packBytes []byte) {
	p.t.Helper()
	const chunk = 64 << 10
	for len(packBytes) > chunk {
		p.send(packBytes[:chunk])
		packBytes = packBytes[chunk:]
	}
	if len(packBytes) > 0 {
		p.send(packBytes)
	}
	if err := p.stream.CloseSend(); err != nil {
		p.t.Fatalf("CloseSend: %v", err)
	}
}

// drain reads every remaining event: data bytes, then the terminal status.
func (p *pushClient) drain() {
	p.t.Helper()
	for {
		ev, err := p.stream.Recv()
		if err != nil {
			p.t.Fatalf("recv: %v", err)
		}
		switch payload := ev.Payload.(type) {
		case *gotdv1.ReceiveEvent_Data:
			p.data.Write(payload.Data)
		case *gotdv1.ReceiveEvent_Status:
			p.status = payload.Status
			return
		}
	}
}

// parseReport decodes the side-band-wrapped report-status document: band-1
// payloads concatenated, then pkt-lines.
func (p *pushClient) parseReport() {
	p.t.Helper()
	p.reported = make(map[string]string)
	for _, line := range pktLines(p.t, unwrapBand1(p.t, p.data.Bytes())) {
		p.parseReportLine(strings.TrimRight(line, "\n"))
	}
}

// unwrapBand1 strips pkt-line framing and keeps only side-band band-1
// payloads. Section flushes are skipped, not terminal: the buffer holds the
// whole session's data events, advertisement first, report last.
func unwrapBand1(t *testing.T, framed []byte) []byte {
	t.Helper()
	dec := gitproto.NewDecoder(nil)
	dec.Feed(framed)
	var flat []byte
	for {
		payload, isFlush, ok := dec.Next()
		if !ok {
			return flat
		}
		if isFlush {
			continue
		}
		if len(payload) > 0 && payload[0] == 1 {
			flat = append(flat, payload[1:]...)
		}
	}
}

// parseReportLine folds one report-status line into the client's outcome.
func (p *pushClient) parseReportLine(line string) {
	switch {
	case line == "":
		// The report's separating empty line.
	case strings.HasPrefix(line, "unpack "):
		p.unpackErr = strings.TrimPrefix(line, "unpack ")
	case strings.HasPrefix(line, "ok "):
		fields := strings.SplitN(line[3:], " ", 2)
		p.reported[fields[0]] = "ok"
	case strings.HasPrefix(line, "ng "):
		fields := strings.SplitN(strings.TrimPrefix(line, "ng "), " ", 2)
		reason := ""
		if len(fields) == 2 {
			reason = fields[1]
		}
		p.reported[fields[0]] = reason
		if p.sideErr == "" {
			p.sideErr = reason
		}
	}
}

// TestReceivePackFastForwardPush pushes one new commit from a real Git pack
// through a full receive-pack session: after report-status ok the daemon's
// registry source has the new ref, the publisher state advanced one sequence
// with the pointer written last, the daemon seeds the new artifacts, and a
// fresh clone from that daemon verifies the pushed commit (§12.4).
func TestReceivePackFastForwardPush(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	worktree := filepath.Dir(gitDir)
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	addSource(t, c, gitDir)
	awaitTorrents(t, c, 2)

	// A client clone carries the push payload: it commits ahead of the
	// daemon-side source, exactly like a push from another checkout.
	clientDir := filepath.Join(root, "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed content\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	oldOID := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main~1"))

	p := pushFromClient(t, c, repoID, clientDir, oldOID, newOID)
	requirePushAccepted(t, p, "refs/heads/main")
	if got := gittest.Git(t, worktree, "rev-parse", "refs/heads/main"); got != newOID+"\n" {
		t.Fatalf("source ref after push = %q, want %s", got, newOID)
	}
	record, err := state.LoadPublisher(state.PublisherDir(gitDir))
	if err != nil {
		t.Fatalf("load publisher state: %v", err)
	}
	if record.Sequence != 2 || record.Refs["refs/heads/main"] != newOID {
		t.Fatalf("publisher state after push = seq %d refs %v, want seq 2 at %s", record.Sequence, record.Refs, newOID)
	}
	awaitTorrents(t, c, 4) // the two new artifacts joined the daemon's seed set

	verifyFreshClone(t, root, gitDir, newOID)
}

// TestReceivePackAcceptsThinPack pins the thin-pack contract: Git's default
// send-pack deltas against objects the receiver is assumed to have, and the
// quarantine's index-pack --fix-thin must resolve them (§12.4 thin pack).
// The pushed head and its content must be served to a fresh clone.
func TestReceivePackAcceptsThinPack(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	worktree := filepath.Dir(gitDir)
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	addSource(t, c, gitDir)
	awaitTorrents(t, c, 2)

	clientDir := filepath.Join(root, "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "thin content\n", "thin commit")
	newOID := gittest.Head(t, clientDir)
	oldOID := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main~1"))

	packBytes := buildClientPackArgs(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, []string{"--thin"}, filepath.Join(t.TempDir(), "thin.pack"))

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	stream, err := c.ReceivePack(ctx)
	if err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	p := newPushClient(t, stream)
	p.header(repoID)
	p.commands([]string{oldOID + " " + newOID + " refs/heads/main"},
		"report-status side-band-64k atomic")
	p.pack(packBytes)
	p.drain()
	p.parseReport()
	requirePushAccepted(t, p, "refs/heads/main")
	if got := refOID(t, worktree, "refs/heads/main"); got != newOID {
		t.Fatalf("source ref after the thin push = %s, want %s", got, newOID)
	}
	cloneDir := verifyFreshCloneHead(t, root, gitDir, newOID)
	if b, err := os.ReadFile(filepath.Join(cloneDir, "pushed.txt")); err != nil || string(b) != "thin content\n" {
		t.Fatalf("fresh clone pushed.txt = %q, %v", b, err)
	}
}

// pushFromClient drives a complete push from a committed client clone: pack
// the delta, send header, commands, and pack bytes, then parse the report.
func pushFromClient(t *testing.T, c *Client, repoID, clientDir, oldOID, newOID string) *pushClient {
	t.Helper()
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	stream, err := c.ReceivePack(ctx)
	if err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	p := newPushClient(t, stream)
	p.header(repoID)
	p.commands([]string{oldOID + " " + newOID + " refs/heads/main"},
		"report-status side-band-64k atomic")
	p.pack(packBytes)
	p.drain()
	p.parseReport()
	return p
}

// requirePushAccepted asserts a fully successful push: OK status with job id
// and locator, and an ok report line for every pushed ref.
func requirePushAccepted(t *testing.T, p *pushClient, refs ...string) {
	t.Helper()
	if p.status.GetCode() != gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatalf("push status = %s (%s); unpack=%q ng=%q",
			p.status.GetCode(), p.status.GetMessage(), p.unpackErr, p.sideErr)
	}
	if p.status.GetJobId() == "" {
		t.Fatal("push status carries no job id")
	}
	if p.status.GetLocator() == "" {
		t.Fatal("push status carries no locator")
	}
	for _, ref := range refs {
		if got := p.reported[ref]; got != "ok" {
			t.Fatalf("report-status for %s = %q, want ok", ref, got)
		}
	}
}

// verifyFreshClone clones through the daemon's pointer and proves the pushed
// head and content are served (§12.4).
// verifyFreshClone clones through the daemon's pointer and proves the
// pushed head is served (§12.4); content is the caller's assertion.
func verifyFreshCloneHead(t *testing.T, root, gitDir, wantOID string) string {
	t.Helper()
	tools, err := cloneTools()
	if err != nil {
		t.Fatalf("build git-remote-got: %v", err)
	}
	cloneDir := filepath.Join(root, "clone")
	cmd := gittest.Command(t, root, "clone", "-q", "got::"+filepath.Join(gitDir, "got", "pointer.json"), cloneDir)
	// Git discovers remote helpers on PATH; prepend the freshly built helper
	// so the test does not depend on a global install.
	replaced := false
	for i, kv := range cmd.Env {
		if strings.HasPrefix(kv, "PATH=") {
			cmd.Env[i] = "PATH=" + tools + string(os.PathListSeparator) + kv[len("PATH="):]
			replaced = true
			break
		}
	}
	if !replaced {
		cmd.Env = append(cmd.Env, "PATH="+tools)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git clone from the daemon's pointer: %v\n%s", err, out)
	}
	if head := gittest.Head(t, cloneDir); head != wantOID {
		t.Fatalf("fresh clone head = %s, want %s", head, wantOID)
	}
	return cloneDir
}

// cloneTools builds git-remote-got once for the whole test binary, the way
// the e2e harness does: git runs remote helpers from PATH, and a machine
// without a global install must still be able to clone got:: remotes.
var cloneTools = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "got-daemon-clone-bin-*")
	if err != nil {
		return "", err
	}
	name := "git-remote-got"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, name), "./cmd/git-remote-got")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New(strings.TrimSpace(string(out)) + ": " + err.Error())
	}
	return dir, nil
})

func verifyFreshClone(t *testing.T, root, gitDir, wantOID string) {
	t.Helper()
	cloneDir := verifyFreshCloneHead(t, root, gitDir, wantOID)
	if b, err := os.ReadFile(filepath.Join(cloneDir, "pushed.txt")); err != nil || string(b) != "pushed content\n" {
		t.Fatalf("fresh clone pushed.txt = %q, %v", b, err)
	}
}

// TestReceivePackStaleOldRefIsRejected proves the stale-update refusal: a
// command whose old OID does not match the advertisement fails per the
// session, and no ref moves (§12.4 wrong old OID).
func TestReceivePackStaleOldRefIsRejected(t *testing.T) {
	root := t.TempDir()
	gitDir, repoID := pushFixture(t, root, "repo")
	worktree := filepath.Dir(gitDir)
	serveForTestAt(t, root)
	c := dialForTest(t, root)
	addSource(t, c, gitDir)

	clientDir := filepath.Join(root, "client")
	gittest.Clone(t, worktree, clientDir)
	gittest.Commit(t, clientDir, "pushed.txt", "pushed content\n", "second commit")
	newOID := gittest.Head(t, clientDir)
	oldOID := strings.TrimSpace(gittest.Git(t, clientDir, "rev-parse", "main~1"))
	packBytes := buildClientPack(t, os.Environ(), clientDir,
		[]string{newOID, "--not", oldOID}, filepath.Join(t.TempDir(), "push.pack"))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := c.ReceivePack(ctx)
	if err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	p := newPushClient(t, stream)
	p.header(repoID)
	// The client lies about the old OID: a well-formed but bogus value.
	wrongOld := "1234567890123456789012345678901234567890"
	p.commands([]string{wrongOld + " " + newOID + " refs/heads/main"},
		"report-status side-band-64k atomic")
	p.pack(packBytes)
	p.drain()
	p.parseReport()

	if p.status.GetCode() == gotdv1.ErrorCode_ERROR_CODE_OK {
		t.Fatal("push with a wrong old OID succeeded")
	}
	if got := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "refs/heads/main")); got == newOID {
		t.Fatal("refs moved although the old OID was wrong")
	}
	if got := strings.TrimSpace(gittest.Git(t, worktree, "rev-parse", "refs/heads/main")); got != oldOID {
		t.Fatalf("source ref = %s, want unchanged %s", got, oldOID)
	}
}
