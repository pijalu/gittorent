// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package logx_test

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/pijalu/got/internal/logx"
)

func TestCumulativeVerbositySelectsDetail(t *testing.T) {
	t.Setenv(logx.EnvDebug, "")
	t.Setenv(logx.EnvVerbose, "")
	for _, test := range []struct {
		level int
		info  bool
		debug bool
		trace bool
	}{
		{level: 0},
		{level: 1, info: true},
		{level: 2, info: true, debug: true},
		{level: 3, info: true, debug: true, trace: true},
	} {
		logx.SetVerbosity(test.level)
		output := captureLogOutput(t, func() {
			logx.Infof("info-detail")
			logx.Debugf("debug-detail")
			logx.Tracef("trace-detail")
		})
		for message, want := range map[string]bool{
			"INFO got: info-detail":   test.info,
			"DEBUG got: debug-detail": test.debug,
			"TRACE got: trace-detail": test.trace,
		} {
			if got := strings.Contains(output, message); got != want {
				t.Errorf("level %d output %q contains %q = %t, want %t", test.level, output, message, got, want)
			}
		}
	}
	logx.ResetVerbosity()
}

func TestVerbosityEnvironmentControlsHelperProcesses(t *testing.T) {
	t.Setenv(logx.EnvDebug, "")
	logx.ResetVerbosity()
	t.Setenv(logx.EnvVerbose, "3")
	if got := logx.Verbosity(); got != 3 {
		t.Fatalf("environment verbosity = %d, want trace", got)
	}
	logx.SetVerbosity(1)
	if got := logx.Verbosity(); got != 1 {
		t.Fatalf("explicit flag did not override environment: %d", got)
	}
	logx.ResetVerbosity()
}

func captureLogOutput(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = old }()
	fn()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	return string(data)
}
