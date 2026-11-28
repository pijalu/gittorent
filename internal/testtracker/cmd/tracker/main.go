// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Command tracker is the test-only BitTorrent tracker the interop script runs. It
// rewrites a seeder's torrents to point at itself, prints the file names and info-hashes
// it prepared, and then answers announces with the seeder's address until interrupted.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/pijalu/gittorent/internal/testtracker"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "tracker: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	torrentDir := flag.String("torrents", "", "directory holding the seeder's .torrent files (required)")
	outDir := flag.String("out", "", "directory to write the rewritten torrents to (required)")
	peer := flag.String("peer", "", "the seeder's address to hand out, host:port (required)")
	advertise := flag.String("advertise-host", "", "the host clients reach this tracker on (required)")
	flag.Parse()

	if *torrentDir == "" || *outDir == "" || *peer == "" || *advertise == "" {
		return fmt.Errorf("-torrents, -out, -peer and -advertise-host are all required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := testtracker.New([]string{*peer})
	if err := server.Start(ctx); err != nil {
		return err
	}
	port, err := server.Port()
	if err != nil {
		return err
	}
	announce := fmt.Sprintf("http://%s/announce", net.JoinHostPort(*advertise, fmt.Sprint(port)))

	rewrites, err := testtracker.RewriteDir(*torrentDir, *outDir, announce)
	if err != nil {
		return err
	}
	fmt.Printf("announce %s\n", announce)
	for _, rewrite := range rewrites {
		fmt.Printf("torrent %s %s %s\n", rewrite.InfoHash.HexString(), rewrite.Name, rewrite.Path)
	}
	fmt.Println("ready")
	os.Stdout.Sync()
	<-ctx.Done()
	return nil
}
