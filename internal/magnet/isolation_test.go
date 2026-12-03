// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package magnet

import (
	"os"
	"testing"

	"github.com/pijalu/gittorent/internal/trackerlist"
)

func TestMain(m *testing.M) {
	_ = os.Setenv(trackerlist.EnvNoTracker, "1")
	os.Exit(m.Run())
}
