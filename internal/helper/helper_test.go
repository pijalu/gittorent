// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package helper_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/helper"
	"github.com/pijalu/gittorent/internal/identity"
)

func serve(t *testing.T, url, input string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := helper.Serve(context.Background(), url, helper.Options{
		Stdin:     strings.NewReader(input),
		Stdout:    &out,
		CacheRoot: t.TempDir(),
	})
	return out.String(), err
}

func TestCapabilitiesAndOptions(t *testing.T) {
	out, err := serve(t, "got::/tmp/pointer.json", "capabilities\noption verbosity 1\noption progress true\n")
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if !strings.HasPrefix(out, "option\nconnect\n\n") {
		t.Fatalf("capabilities reply = %q", out)
	}
	if strings.Count(out, "ok\n") != 2 {
		t.Fatalf("option replies = %q, want two ok lines", out)
	}
}

// TestPushNeedsPointerFile proves receive-pack is now attempted rather than
// refused wholesale: a push whose URL does not name a pointer file fails with
// the pointer remedy instead of a blanket read-only error.
func TestPushNeedsPointerFile(t *testing.T) {
	_, err := serve(t, "got::/tmp/no-such-pointer.json", "capabilities\nconnect git-receive-pack\n")
	if !errors.Is(err, helper.ErrPushNeedsPointer) {
		t.Fatalf("Serve error = %v, want ErrPushNeedsPointer", err)
	}
}

func TestUnsupportedCommandIsRejected(t *testing.T) {
	_, err := serve(t, "got::/tmp/pointer.json", "capabilities\nbogus command\n")
	if !errors.Is(err, helper.ErrUnsupportedCommand) {
		t.Fatalf("Serve error = %v, want ErrUnsupportedCommand", err)
	}
}

// TestRepositoryIDRemoteRejectsBadID proves a repository-id remote now reaches a
// real DHT resolver instead of the "needs a later milestone" placeholder, and
// that a malformed ID fails before any discovery work.
func TestRepositoryIDRemoteRejectsBadID(t *testing.T) {
	_, err := serve(t, "got::got1abcdef", "capabilities\nconnect git-upload-pack\n")
	if err == nil {
		t.Fatal("Serve accepted a malformed repository id")
	}
	if !strings.Contains(err.Error(), "invalid repository id") {
		t.Fatalf("error does not explain the malformed id: %v", err)
	}
	if strings.Contains(err.Error(), "later milestone") {
		t.Fatalf("the placeholder error is still in place: %v", err)
	}
}

// TestRepositoryIDRemoteObeysOffSwitch proves discovery is refused loudly with a
// remedy when the user turned it off (plan.md §9.3, §9.7).
func TestRepositoryIDRemoteObeysOffSwitch(t *testing.T) {
	t.Setenv("GOT_DHT", "off")
	key, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	_, err = serve(t, "got::"+key.ID(), "capabilities\nconnect git-upload-pack\n")
	if err == nil {
		t.Fatal("Serve resolved a repository id with GOT_DHT=off")
	}
	if !strings.Contains(err.Error(), "GOT_DHT") || !strings.Contains(err.Error(), "magnet") {
		t.Fatalf("error does not name the remedy: %v", err)
	}
}

func TestEmptyURLErrors(t *testing.T) {
	_, err := serve(t, "got::", "connect git-upload-pack\n")
	if err == nil {
		t.Fatal("Serve accepted an empty remote URL")
	}
}

// TestEOFBeforeConnect proves a helper invoked only for capabilities exits
// cleanly, which is what Git does when it probes a remote.
func TestEOFBeforeConnect(t *testing.T) {
	out, err := serve(t, "got::/tmp/pointer.json", "")
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if out != "" {
		t.Fatalf("Serve wrote %q on empty input", out)
	}
}

// TestRemoteEndpointRejectedWithRemedy pins the §7 contract: the helper
// fetches onto the shared local verified mirror, so a remote daemon endpoint
// in its environment is refused with a remedy when a fetch would actually
// happen — never silently downloaded around (plan/daemon.md §7, §8).
func TestRemoteEndpointRejectedWithRemedy(t *testing.T) {
	t.Setenv("GOT_DAEMON_ENDPOINT", "remote.example:7073")
	t.Setenv("GOT_NO_DAEMON", "")
	_, err := serve(t, "got::/tmp/pointer.json", "capabilities\nconnect git-upload-pack\n")
	if err == nil {
		t.Fatal("Serve succeeded with a remote endpoint; want the §7 refusal")
	}
	if !errors.Is(err, helper.ErrRemoteEndpoint) {
		t.Fatalf("error = %v, want ErrRemoteEndpoint", err)
	}
	for _, want := range []string{"unset", "GOT_NO_DAEMON=1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q, want the remedy to mention %s", err, want)
		}
	}
}

// TestRemoteEndpointBypassFetchesDirectly is the documented remedy: with
// GOT_NO_DAEMON=1 beside the endpoint the helper runs the ordinary direct
// path, so the capabilities handshake succeeds.
func TestRemoteEndpointBypassFetchesDirectly(t *testing.T) {
	t.Setenv("GOT_DAEMON_ENDPOINT", "remote.example:7073")
	t.Setenv("GOT_NO_DAEMON", "1")
	out, err := serve(t, "got::/tmp/pointer.json", "capabilities\n")
	if err != nil {
		t.Fatalf("Serve under the bypass: %v", err)
	}
	if !strings.HasPrefix(out, "option\nconnect\n\n") {
		t.Fatalf("capabilities reply = %q", out)
	}
}
