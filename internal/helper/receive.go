// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package helper

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/daemon"
	"github.com/pijalu/gittorent/internal/gitproto"
	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
	"github.com/pijalu/gittorent/internal/pointer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrPushNeedsDaemon reports a push against a got:: remote with no daemon to
// receive it: receive-pack lives in the daemon that holds the signing key.
var ErrPushNeedsDaemon = errors.New("git push needs a running daemon with the repository registered")

// ErrPushNeedsPointer reports a push whose URL does not name a local pointer
// file: only the repository's own pointer (default <git-dir>/got/pointer.json)
// identifies where the writable registered repository lives.
var ErrPushNeedsPointer = errors.New("git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json")

// connectReceivePack runs the receive-pack half of the helper: it pipes Git's
// advertisement-and-pack conversation through the daemon's authenticated
// Publisher.ReceivePack stream (plan/daemon.md §12.2). The helper stays a
// byte pipe — it never parses the pack.
func connectReceivePack(ctx context.Context, url string, in *bufio.Reader, out *bufio.Writer, opts Options) error {
	pointerPath := strings.TrimPrefix(url, "file:")
	repository, err := pushRepository(pointerPath)
	if err != nil {
		return err
	}
	client, closeClient, err := dialPushDaemon(ctx, pointerPath)
	if err != nil {
		return err
	}
	defer closeClient()
	stream, err := client.ReceivePack(ctx)
	if err != nil {
		return fmt.Errorf("open receive-pack stream: %w", err)
	}
	header := &gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Header{Header: &gotdv1.ReceiveHeader{
		Header:       &gotdv1.RequestHeader{Protocol: daemon.ProtocolVersion, IdempotencyKey: sessionKey()},
		RepositoryId: repository,
	}}}
	if err := stream.Send(header); err != nil {
		return fmt.Errorf("send receive-pack header: %w", err)
	}
	if err := writeFlush(out, "\n"); err != nil {
		return err
	}
	return pumpReceivePack(ctx, stream, in, opts.Stdout)
}

// pushRepository resolves the push target: the pointer file names the
// repository identity.
func pushRepository(pointerPath string) (string, error) {
	if pointerPath == "" {
		return "", ErrPushNeedsPointer
	}
	ptr, err := pointer.ReadFile(pointerPath)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrPushNeedsPointer, pointerPath, err)
	}
	return ptr.Repository, nil
}

// dialPushDaemon connects to the daemon that can receive the push: the
// remote endpoint when one is configured (TLS with the documented
// credential variables), otherwise the local daemon behind the state root.
func dialPushDaemon(ctx context.Context, pointerPath string) (*daemon.Client, func(), error) {
	settings, err := daemon.Resolve(daemon.Options{})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrPushNeedsDaemon, err)
	}
	if !settings.UseDaemon {
		return nil, nil, fmt.Errorf("%w: no daemon policy; start one with 'got daemon start' and register the repository with 'got daemon repo add'", ErrPushNeedsDaemon)
	}
	if settings.Endpoint != "" {
		target := daemon.RemoteTarget{
			Addr:     settings.Endpoint,
			CACert:   os.Getenv(daemon.EnvRemoteCA),
			User:     os.Getenv(daemon.EnvRemoteUser),
			Password: os.Getenv(daemon.EnvPassword),
		}
		c, err := daemon.DialRemote(ctx, target)
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close() }, nil
	}
	c, err := daemon.DialLocal(ctx, settings.StateDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: dial the local daemon (%v); start one with 'got daemon start' and register the repository with 'got daemon repo add'", ErrPushNeedsDaemon, err)
	}
	return c, func() { _ = c.Close() }, nil
}

// pumpReceivePack drives the two halves of the conversation. The daemon's
// first reply is the ref advertisement, and Git sends nothing until it has
// read it — so the advertisement is forwarded before the request is pumped,
// and a session refused before that point surfaces without waiting on Git
// (§12.2). The request side then runs free: its outcome no longer matters
// once the daemon's terminal status has arrived, and the helper's lifetime
// ends with this function.
func pumpReceivePack(ctx context.Context, stream gotdv1.Publisher_ReceivePackClient, in *bufio.Reader, stdout io.Writer) error {
	refused, err := receiveAdvertisement(stream, stdout)
	if err != nil {
		return explainReadOnly(err)
	}
	if refused != nil {
		return refusalError(refused)
	}
	go func() {
		_ = streamGitRequest(stream, io.MultiReader(in, os.Stdin))
	}()
	status, recvErr := receiveGitReply(stream, stdout)
	if recvErr != nil {
		return recvErr
	}
	if status == nil {
		return fmt.Errorf("receive-pack session ended without a status")
	}
	return refusalError(status)
}

// receiveAdvertisement reads the daemon's first reply event: the ref
// advertisement bytes, or a terminal status when the session is refused
// before any protocol bytes exist. It returns the status only in the latter
// case.
func receiveAdvertisement(stream gotdv1.Publisher_ReceivePackClient, stdout io.Writer) (*gotdv1.ReceiveStatus, error) {
	ev, err := stream.Recv()
	if err != nil {
		return nil, fmt.Errorf("receive-pack reply: %w", err)
	}
	if d := ev.GetData(); d != nil {
		if _, err := stdout.Write(d); err != nil {
			return nil, fmt.Errorf("write git reply: %w", err)
		}
	}
	if st := ev.GetStatus(); st != nil {
		return st, nil
	}
	return nil, nil
}

// refusalError turns a terminal ReceiveStatus into the helper's exit error;
// an OK status means the push was accepted.
func refusalError(st *gotdv1.ReceiveStatus) error {
	if st.Code != gotdv1.ErrorCode_ERROR_CODE_OK {
		return fmt.Errorf("push refused: %s", st.Message)
	}
	return nil
}

// explainReadOnly restates the daemon's generic anti-enumeration refusal for
// the one caller who cannot be misled by it: a push addressed by the
// repository's own pointer already knows the repository exists (§12.1), so
// "not writable through receive-pack" means, honestly, that this publication
// is read-only from where they stand. Every other refusal keeps its message —
// in particular the administrator requirement for remote daemons.
func explainReadOnly(err error) error {
	st := status.Code(err)
	if st != codes.PermissionDenied {
		return err
	}
	if strings.Contains(status.Convert(err).Message(), "not writable through receive-pack") {
		return status.Error(codes.PermissionDenied,
			"remote is read-only: the daemon serving this pointer does not accept pushes")
	}
	return err
}

// streamGitRequest forwards Git's receive-pack request: pkt-line command
// frames up to the section flush, then the raw pack bytes until Git closes
// its side — exactly how send-pack pipelines the pack behind the commands.
func streamGitRequest(stream gotdv1.Publisher_ReceivePackClient, gitIn io.Reader) error {
	dec := gitproto.NewDecoder(nil)
	for {
		if payload, isFlush, ok := dec.Next(); ok {
			if err := sendCommandFrame(stream, payload, isFlush); err != nil {
				return err
			}
			if isFlush {
				return streamPack(stream, gitIn, dec.Rest())
			}
			continue
		}
		if err := feedGitInput(dec, gitIn); err != nil {
			if errors.Is(err, io.EOF) {
				// Git always flushes the command section; a stream that ends
				// first carried no commands at all.
				return stream.CloseSend()
			}
			return err
		}
	}
}

// sendCommandFrame forwards one request pkt-line, flush included. The daemon
// re-decodes frames as pkt-lines, so the wire bytes must keep their length
// prefix: re-encode the decoded line (the flush re-encodes as "0000").
func sendCommandFrame(stream gotdv1.Publisher_ReceivePackClient, payload string, isFlush bool) error {
	frame := []byte(gitproto.Encode(payload))
	if isFlush {
		frame = []byte(gitproto.Flush())
	}
	return stream.Send(&gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Data{Data: frame}})
}

// feedGitInput reads the next chunk of Git's request into the decoder. EOF is
// returned as io.EOF so the caller can close the send side cleanly.
func feedGitInput(dec *gitproto.Decoder, gitIn io.Reader) error {
	buf := make([]byte, 64*1024)
	for {
		n, err := gitIn.Read(buf)
		if n > 0 {
			dec.Feed(buf[:n])
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// streamPack forwards the raw pack bytes and closes the send side, which is
// the pack's delimiter.
func streamPack(stream gotdv1.Publisher_ReceivePackClient, gitIn io.Reader, head []byte) error {
	if len(head) > 0 {
		if err := sendPackFrame(stream, head); err != nil {
			return err
		}
	}
	buf := make([]byte, 64*1024)
	for {
		n, err := gitIn.Read(buf)
		if n > 0 {
			if err := sendPackFrame(stream, buf[:n]); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, io.EOF) {
			return stream.CloseSend()
		}
		if err != nil {
			return err
		}
	}
}

func sendPackFrame(stream gotdv1.Publisher_ReceivePackClient, data []byte) error {
	return stream.Send(&gotdv1.ReceiveFrame{Payload: &gotdv1.ReceiveFrame_Data{Data: append([]byte(nil), data...)}})
}

// receiveGitReply copies every data event to Git and returns the terminal
// status.
func receiveGitReply(stream gotdv1.Publisher_ReceivePackClient, stdout io.Writer) (*gotdv1.ReceiveStatus, error) {
	for {
		ev, err := stream.Recv()
		if err != nil {
			return nil, fmt.Errorf("receive-pack reply: %w", err)
		}
		if d := ev.GetData(); d != nil {
			if _, err := stdout.Write(d); err != nil {
				return nil, fmt.Errorf("write git reply: %w", err)
			}
		}
		if st := ev.GetStatus(); st != nil {
			return st, nil
		}
	}
}

// sessionKey mints the push's idempotency key: one per helper invocation, so
// a retried `git push` is a new session and a mid-session transport retry
// within the daemon stays attachable (§12.2).
func sessionKey() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("push-%d", os.Getpid())
	}
	return "gitpush-" + hex.EncodeToString(b[:])
}
