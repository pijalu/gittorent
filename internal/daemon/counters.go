// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Cumulative byte counters live in one simple JSON file (counters.json).
// There is deliberately no database: the file is small, human-editable, and
// rewritten atomically, which is all restart-persistent statistics need.

// countersFormat is the counters.json format generation. A file carrying a
// different format loads as zero, so a downgrade never fails a start.
const countersFormat = 1

// countersFile is the on-disk shape of counters.json.
type countersFile struct {
	Format     int   `json:"format"`
	Uploaded   int64 `json:"uploaded_bytes"`
	Downloaded int64 `json:"downloaded_bytes"`
}

// loadCounters reads the persisted cumulative counters. Absence is the zero
// state; a corrupt or foreign-format file is tolerated as zero too, because
// byte accounting must never keep a daemon from starting.
func loadCounters(path string) (uploaded, downloaded int64, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("read counters: %w", err)
	}
	var c countersFile
	if json.Unmarshal(raw, &c) != nil || c.Format != countersFormat {
		return 0, 0, nil
	}
	return c.Uploaded, c.Downloaded, nil
}

// saveCountersAtomic rewrites counters.json through a same-directory temp
// file, so a crash mid-write never truncates the previous counters.
func saveCountersAtomic(path string, uploaded, downloaded int64) error {
	raw, err := json.MarshalIndent(countersFile{
		Format:     countersFormat,
		Uploaded:   uploaded,
		Downloaded: downloaded,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".counters-*")
	if err != nil {
		return fmt.Errorf("create counters temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op after a successful rename
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write counters: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod counters: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close counters: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("install counters: %w", err)
	}
	return nil
}
