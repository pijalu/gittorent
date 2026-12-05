// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pijalu/got/internal/logx"
)

func TestDetachedChildInheritsVerbosity(t *testing.T) {
	logx.SetVerbosity(3)
	t.Cleanup(logx.ResetVerbosity)
	state := t.TempDir()
	logPath := filepath.Join(state, "startup.log")
	file, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	command, err := spawnCommand("got-test", state, file, []string{"--no-tracker"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(command.Args[1:5], []string{"daemon", "start", "--foreground", "-vvv"}) {
		t.Fatalf("detached argv loses trace level: %q", command.Args)
	}
}

func TestConnectionDiagnosticsNeverContainCredentials(t *testing.T) {
	logx.SetVerbosity(3)
	t.Cleanup(logx.ResetVerbosity)
	output := captureDaemonLogs(t, func() {
		client, err := DialRemote(context.Background(), RemoteTarget{
			Addr: "daemon.example:4430", User: "secret-user", Password: "secret-password",
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = client.Close()
	})
	for _, want := range []string{"INFO got: connecting to remote daemon", "address=daemon.example:4430", "TRACE got: remote daemon RPC client ready"} {
		if !strings.Contains(output, want) {
			t.Errorf("connection logs omit %q:\n%s", want, output)
		}
	}
	for _, secret := range []string{"secret-user", "secret-password", "authorization"} {
		if strings.Contains(output, secret) {
			t.Errorf("connection logs expose %q:\n%s", secret, output)
		}
	}
}

func captureDaemonLogs(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = old }()
	fn()
	_ = writer.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	return string(data)
}
