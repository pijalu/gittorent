// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package source

import (
	"os"
	"testing"

	"github.com/pijalu/got/internal/trackerlist"
)

func TestMain(m *testing.M) {
	_ = os.Setenv(trackerlist.EnvNoTracker, "1")
	os.Exit(m.Run())
}
