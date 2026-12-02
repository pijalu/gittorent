// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/gittorent/internal/testtracker"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// TestPeerAnnouncesStartedAndStopped is the empirical probe behind the
// tracker gates: a loopback peer configured with a real tracker announces
// started when it mounts a torrent, and stopped when the client closes. This
// is what makes the e2e gates observable — and what no exported library
// counter provides, which is why the gauge exists alongside it.
func TestPeerAnnouncesStartedAndStopped(t *testing.T) {
	tr, err := testtracker.NewRecorder()
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	defer tr.Close()
	root := t.TempDir()
	desc, staging := stageInDir(t, root, 4096)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	peer, err := torrentx.OpenPeer(torrentx.PeerConfig{
		DataDir:  filepath.Join(root, "announcer"),
		Trackers: [][]string{{tr.URL()}},
	})
	if err != nil {
		t.Fatalf("OpenPeer: %v", err)
	}
	if _, err := peer.HoldIn(ctx, staging.Path(), desc.Metainfo); err != nil {
		t.Fatalf("HoldIn: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if tr.Started(desc.InfoHash) >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := tr.Started(desc.InfoHash); n != 1 {
		t.Fatalf("tracker recorded %d started peers, want the mount announce", n)
	}

	peer.Close()
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if tr.Stopped(desc.InfoHash) >= 1 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("tracker recorded no stopped event after Close; events: %+v", tr.Events(desc.InfoHash))
}
