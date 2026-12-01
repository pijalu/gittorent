// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// maxSunPathBytes is the usable path length for an AF_UNIX sockaddr on the
// strictest supported platform (the BSDs' 104-byte sun_path): state roots
// near the kernel limit must not hand the socket a path that fails to bind.
const maxSunPathBytes = 103

// socketPath is the local IPC endpoint under the state root. The state
// directory is user-only (PrepareState enforces it), and the server checks
// peer credentials on every connection where the platform reports them.
//
// Long state roots fall back to a short per-user socket name in the user's
// temporary directory: the name embeds a digest of the state root, so two
// profiles cannot collide, and the binding checks on connect (plus the
// digest) keep the fallback scoped to one user.
func socketPath(stateDir string) string {
	path := filepath.Join(stateDir, "daemon.sock")
	if len(path) <= maxSunPathBytes {
		return path
	}
	name := fmt.Sprintf("gotd-%x.sock", sha256Prefix(stateDir))
	return filepath.Join(os.TempDir(), name)
}

// sha256Prefix is the first 8 bytes of SHA-256(stateDir) as a hex string.
func sha256Prefix(stateDir string) string {
	sum := sha256.Sum256([]byte(stateDir))
	return hex.EncodeToString(sum[:8])
}
