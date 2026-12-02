// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package helper

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	gotdv1 "github.com/pijalu/gittorent/internal/gotd/v1"
)

// fakeReceiveStream replays canned events and errors: the helper-side twin of
// the daemon tests' fake server stream.
type fakeReceiveStream struct {
	grpc.ClientStream
	events    []*gotdv1.ReceiveEvent
	errs      []error
	sent      []*gotdv1.ReceiveFrame
	closeSend int
}

func (f *fakeReceiveStream) Send(frame *gotdv1.ReceiveFrame) error {
	f.sent = append(f.sent, frame)
	return nil
}

func (f *fakeReceiveStream) CloseSend() error {
	f.closeSend++
	return nil
}

func (f *fakeReceiveStream) Recv() (*gotdv1.ReceiveEvent, error) {
	if len(f.events) > 0 {
		ev := f.events[0]
		f.events = f.events[1:]
		return ev, nil
	}
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	// Over-reading parks forever, so a stray extra Recv fails the test as a
	// timeout instead of silently returning success.
	<-make(chan struct{})
	return nil, nil
}

// hangingReader never returns: it models Git holding its stdin open because
// the helper never delivered the advertisement.
type hangingReader struct{}

func (hangingReader) Read([]byte) (int, error) {
	<-make(chan struct{})
	return 0, io.EOF
}

// TestPumpRefusalSurfacesWithoutGitStdin pins the refusal ordering: when the
// daemon refuses the session before any advertisement, the helper must fail
// immediately — Git sends nothing until it sees the advertisement, so waiting
// for Git's side first deadlocks the push (§12.2).
func TestPumpRefusalSurfacesWithoutGitStdin(t *testing.T) {
	stream := &fakeReceiveStream{errs: []error{
		status.Error(codes.PermissionDenied, "receive-pack on repo requires an administrator account"),
	}}
	err := pumpReceivePack(context.Background(), stream, bufio.NewReader(hangingReader{}), io.Discard)
	if err == nil {
		t.Fatal("pump accepted a refused session")
	}
	if !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("refusal error %q does not name the requirement", err)
	}
}

// TestPumpExplainsReadOnlyRefusal pins the user-facing half of the
// anti-enumeration contract: the daemon refuses a push for a repository it
// does not publish with one generic message (§12.1), but the helper's caller
// addressed this repository by its own pointer, so the generic text becomes
// the honest explanation — the publication is read-only from where they stand.
func TestPumpExplainsReadOnlyRefusal(t *testing.T) {
	stream := &fakeReceiveStream{errs: []error{
		status.Error(codes.PermissionDenied, "repository got1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa is not writable through receive-pack"),
	}}
	err := pumpReceivePack(context.Background(), stream, bufio.NewReader(hangingReader{}), io.Discard)
	if err == nil {
		t.Fatal("pump accepted a refused session")
	}
	if !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("generic refusal %q does not explain read-only", err)
	}
}

// TestPumpForwardsAdvertisementThenStatus pins the happy path: the first
// reply event is forwarded to Git before the request is pumped, and the
// terminal status decides the exit.
func TestPumpForwardsAdvertisementThenStatus(t *testing.T) {
	stream := &fakeReceiveStream{events: []*gotdv1.ReceiveEvent{
		{Payload: &gotdv1.ReceiveEvent_Data{Data: []byte("advertisement pkt-lines\n")}},
		{Payload: &gotdv1.ReceiveEvent_Status{Status: &gotdv1.ReceiveStatus{Code: gotdv1.ErrorCode_ERROR_CODE_OK}}},
	}}
	var out strings.Builder
	err := pumpReceivePack(context.Background(), stream, bufio.NewReader(strings.NewReader("")), &out)
	if err != nil {
		t.Fatalf("pump failed on an accepted push: %v", err)
	}
	if !strings.Contains(out.String(), "advertisement pkt-lines") {
		t.Fatalf("advertisement never reached Git: %q", out.String())
	}
	waitFor(t, func() bool { return stream.closeSend == 1 }, "the pack delimiter (CloseSend)")
}

// TestPumpReportsPackPhaseRefusal pins the pack-phase contract: the
// advertisement flows, Git's request is pumped to EOF, and a non-OK terminal
// status becomes the refusal error.
func TestPumpReportsPackPhaseRefusal(t *testing.T) {
	stream := &fakeReceiveStream{events: []*gotdv1.ReceiveEvent{
		{Payload: &gotdv1.ReceiveEvent_Data{Data: []byte("advertisement pkt-lines\n")}},
		{Payload: &gotdv1.ReceiveEvent_Status{Status: &gotdv1.ReceiveStatus{
			Code:    gotdv1.ErrorCode_ERROR_CODE_CONFLICT,
			Message: "non-fast-forward",
		}}},
	}}
	var out strings.Builder
	err := pumpReceivePack(context.Background(), stream, bufio.NewReader(strings.NewReader("")), &out)
	if err == nil || !strings.Contains(err.Error(), "non-fast-forward") {
		t.Fatalf("pack-phase refusal = %v, want the status message", err)
	}
}

// Compile-time guard: the fake satisfies the generated stream interface.
var _ gotdv1.Publisher_ReceivePackClient = (*fakeReceiveStream)(nil)

// waitFor polls a condition on the pump's fire-and-forget request side; the
// goroutine outlives pumpReceivePack, so its observable effects land shortly
// after the terminal status.
func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s never happened", what)
}
