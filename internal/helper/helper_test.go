// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package helper_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/gittorent/internal/helper"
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

func TestPushIsRejected(t *testing.T) {
	_, err := serve(t, "got::/tmp/pointer.json", "capabilities\nconnect git-receive-pack\n")
	if !errors.Is(err, helper.ErrReadOnly) {
		t.Fatalf("Serve error = %v, want ErrReadOnly", err)
	}
}

func TestUnsupportedCommandIsRejected(t *testing.T) {
	_, err := serve(t, "got::/tmp/pointer.json", "capabilities\nbogus command\n")
	if !errors.Is(err, helper.ErrUnsupportedCommand) {
		t.Fatalf("Serve error = %v, want ErrUnsupportedCommand", err)
	}
}

func TestRepositoryIDRemoteNeedsDHT(t *testing.T) {
	_, err := serve(t, "got::got1abcdef", "capabilities\nconnect git-upload-pack\n")
	if err == nil {
		t.Fatal("Serve accepted a repository-id remote")
	}
	if !strings.Contains(err.Error(), "repository id") || !strings.Contains(err.Error(), "pointer") {
		t.Fatalf("error does not explain the missing resolver: %v", err)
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
