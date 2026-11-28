// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pijalu/gittorent/internal/swarm"
)

// Environment variables that configure discovery. `GOT_DHT=off` disables it
// entirely: everything answerable from a hint or the cache keeps working, and
// nothing degrades to a server because there is none (§9.3).
const (
	EnvDHT       = "GOT_DHT"
	EnvBootstrap = "GOT_DHT_BOOTSTRAP"
	EnvListen    = "GOT_DHT_LISTEN"
)

// ErrDiscoveryOff reports a command that needs the DHT while the user turned it
// off. It is a configuration error, never an availability failure.
var ErrDiscoveryOff = errors.New("dht discovery is disabled")

// Off reports whether discovery has been switched off.
func Off() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvDHT))) {
	case "off", "0", "false", "no":
		return true
	default:
		return false
	}
}

// Options are the discovery settings a command exposes on its command line. They
// override the environment, so a flag always wins over GOT_DHT.
type Options struct {
	// Bootstrap lists DHT nodes to start from. Empty means the public routers,
	// unless Offline is set.
	Bootstrap []string
	// Offline forbids discovery entirely: cache and explicit hints only.
	Offline bool
	// ListenAddr overrides the UDP listen address.
	ListenAddr string
}

// Config turns CLI options into a node configuration.
func (o Options) Config() (Config, error) {
	if o.Offline {
		return Config{}, fmt.Errorf("%w: --offline forbids network discovery; clone from a pointer, a magnet link or a cached repository",
			ErrDiscoveryOff)
	}
	return Config{
		ListenAddr:      listenAddrOrPublic(o.ListenAddr),
		Bootstrap:       o.Bootstrap,
		GlobalBootstrap: len(o.Bootstrap) == 0,
	}, nil
}

// FromEnv builds a node configuration from the environment. An explicit
// bootstrap list is the whole network definition a private or offline
// deployment needs; without one, the public routers are used.
func FromEnv() (Config, error) {
	if Off() {
		return Config{}, fmt.Errorf("%w: set GOT_DHT=on to resolve a repository ID through the dht, "+
			"or use got::magnet:?xt=urn:btih:… / a pointer file", ErrDiscoveryOff)
	}
	return Config{
		ListenAddr:      listenAddrOrPublic(os.Getenv(EnvListen)),
		Bootstrap:       swarm.SplitList(os.Getenv(EnvBootstrap)),
		GlobalBootstrap: len(swarm.SplitList(os.Getenv(EnvBootstrap))) == 0,
	}, nil
}

// listenAddrOrPublic turns an unset override into the public listen address. A
// discovery node bound to loopback can send queries, but every datagram it sends
// carries a loopback source address, so no router answers it: discovery would look
// enabled and silently find nobody. Tests bind loopback on purpose and pass the
// address explicitly.
func listenAddrOrPublic(addr string) string {
	if trimmed := strings.TrimSpace(addr); trimmed != "" {
		return trimmed
	}
	return PublicListenAddr
}
