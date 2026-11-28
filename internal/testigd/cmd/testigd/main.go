// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Command testigd runs a test-only UPnP gateway that installs real nftables port
// forwards. The end-to-end scripts build it for the container's platform and run it
// inside the router network namespace, so a publisher behind that router can ask for a
// mapping the way it would ask a real home router.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/pijalu/gittorent/internal/testigd"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "testigd: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	externalIP := flag.String("external-ip", "", "address to report over GetExternalIPAddress (required)")
	listen := flag.String("http", "", "HTTP listen address for the description and control endpoints (required)")
	advertise := flag.String("advertise-host", "", "host peers fetch the description from (default: the listen host)")
	ssdpInterface := flag.String("ssdp-interface", "", "interface to join the SSDP group on (default: all)")
	table := flag.String("nft-table", "", "nftables table for the forward rules, e.g. ip")
	chain := flag.String("nft-chain", "", "nftables chain for the forward rules, e.g. 'nat pre'")
	inInterface := flag.String("nft-in-interface", "", "interface the forwarded traffic arrives on, e.g. wan0")
	verbose := flag.Bool("verbose", false, "log every request")
	flag.Parse()

	ip := net.ParseIP(*externalIP)
	if ip == nil {
		return fmt.Errorf("-external-ip %q is not an IP address", *externalIP)
	}
	opts := testigd.Options{
		ExternalIP:    ip,
		ListenAddr:    *listen,
		AdvertiseHost: *advertise,
		SSDPInterface: *ssdpInterface,
	}
	if *table != "" || *chain != "" {
		opts.Forwarder = &testigd.NFTForwarder{Table: *table, Chain: *chain, InInterface: *inInterface}
	}
	if *verbose {
		opts.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "testigd: "+format+"\n", args...)
		}
	}

	gateway, err := testigd.New(opts)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := gateway.Start(ctx); err != nil {
		return err
	}
	fmt.Printf("testigd: external %s, description %s, ssdp %s\n",
		gateway.ExternalIP(), gateway.Location(), *ssdpInterface)
	os.Stdout.Sync()
	<-ctx.Done()
	return nil
}
