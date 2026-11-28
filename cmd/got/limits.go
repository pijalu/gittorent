// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"os"

	"github.com/pijalu/gittorent/internal/torrentx"
)

// limitFlags is the resource surface of the serving commands. Publishing from a laptop and
// seeding from a small server are the same command, and only the second one usually cares —
// so the defaults stay "unlimited" and the flags exist to say otherwise once.
type limitFlags struct {
	upload   string
	download string
	peers    string
}

// register adds the flags to a command's set.
func (f *limitFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.upload, "max-upload", "",
		"cap what this node sends, e.g. 500k or 2M (default unlimited, or GOT_MAX_UPLOAD)")
	fs.StringVar(&f.download, "max-download", "",
		"cap what this node receives, e.g. 500k or 2M (default unlimited, or GOT_MAX_DOWNLOAD)")
	fs.StringVar(&f.peers, "max-peers", "",
		"cap established connections per torrent (default: the library's, or GOT_MAX_PEERS)")
}

// resolve turns the flags, the environment and the defaults into one Limits value. A flag
// beats the environment so a one-off `--max-upload 200k` works in a shell that exports a
// different cap for the service.
func (f *limitFlags) resolve() (torrentx.Limits, error) {
	limits, err := torrentx.LimitsFromEnv()
	if err != nil {
		return torrentx.Limits{}, err
	}
	if f.upload != "" {
		if limits.UploadBytesPerSecond, err = torrentx.ParseRate(f.upload); err != nil {
			return torrentx.Limits{}, err
		}
	}
	if f.download != "" {
		if limits.DownloadBytesPerSecond, err = torrentx.ParseRate(f.download); err != nil {
			return torrentx.Limits{}, err
		}
	}
	if f.peers != "" {
		if limits.PeersPerTorrent, err = torrentx.ParseCount(f.peers); err != nil {
			return torrentx.Limits{}, err
		}
	}
	return limits, nil
}

// EnvChunkBytes is the environment variable a service sets instead of passing --chunk-bytes
// on every publication.
const EnvChunkBytes = "GOT_CHUNK_BYTES"

// resolveChunkBytes turns the flag, the environment and the default into a chunk target. A
// flag beats the environment, which beats chunk.DefaultTargetBytes (zero means "use it").
func resolveChunkBytes(flagValue string) (int64, error) {
	if flagValue != "" {
		return torrentx.ParseRate(flagValue)
	}
	value := os.Getenv(EnvChunkBytes)
	if value == "" {
		return 0, nil
	}
	return torrentx.ParseRate(value)
}
