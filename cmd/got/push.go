// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/pijalu/got/internal/logx"
)

// runPush hands `git push` the got remote helper: a push to a got:: remote
// rides the daemon's authenticated receive-pack (plan/daemon.md §12), and
// everything else is canonical git — refspecs, --force, progress.
func runPush(args []string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("got push needs a canonical git on PATH: %w", err)
	}
	helperDir, err := helperInstallDir()
	if err != nil {
		return err
	}
	cmd := exec.Command("git", append([]string{"push"}, args...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = append(os.Environ(),
		"PATH="+helperDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		logx.Environment(),
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git push: %w", err)
	}
	return nil
}
