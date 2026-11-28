// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package torrentx

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/anacrolix/log"
	"github.com/anacrolix/upnp"
)

// This file answers one question: what address should a publication advertise, so
// that another machine can dial it? The socket knows which port it got; it does not
// know which of its host's addresses the rest of the network can reach, and with a
// wildcard bind it does not even know which host it is. Announcing the listen
// address verbatim is therefore wrong — `0.0.0.0:6881` or `127.0.0.1:6881` names no
// machine a peer can reach.

// publicProbeTimeout bounds the outbound-address probe. It opens a UDP socket and
// closes it; no packet is sent, so nothing on the network is contacted.
const publicProbeTimeout = 2 * time.Second

// announceAddrs returns the addresses other machines should be told, best first:
//
//  1. the host the caller explicitly bound to, when it is not a wildcard;
//  2. the host's primary outbound address, with the port the socket actually got;
//  3. the external address a router reports over UPnP, when one is available.
//
// The result can be empty, which means "this node is not reachable from another
// machine" — the honest answer on a host with no route out.
func (p *Peer) announceAddrs(explicitHost string) []string {
	port, err := p.Port()
	if err != nil {
		return nil
	}
	if host := dialableHost(explicitHost); host != "" {
		return []string{net.JoinHostPort(host, fmt.Sprint(port))}
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(host string) {
		if host == "" {
			return
		}
		addr := net.JoinHostPort(host, fmt.Sprint(port))
		if _, dup := seen[addr]; dup {
			return
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	add(primaryOutboundAddr())
	add(p.externalAddr())
	return out
}

// dialableHost returns the host part of a listen address when it names a single
// machine, and "" for a wildcard bind, which names none.
func dialableHost(host string) string {
	host = strings.TrimSpace(host)
	// A bracketed IPv6 literal names the same host as the bare form.
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return ""
		}
		return ip.String()
	}
	return host
}

// primaryOutboundAddr reports the address the host would reach the internet from.
// A UDP socket connected to a public address is enough: the kernel picks the source
// address from the routing table and no packet is ever sent.
func primaryOutboundAddr() string {
	conn, err := net.DialTimeout("udp4", "203.0.113.1:9", publicProbeTimeout)
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	udp, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || udp.IP.IsUnspecified() || udp.IP.IsLoopback() {
		return ""
	}
	return udp.IP.String()
}

// upnpDiscoverTimeout bounds the gateway search. Discovery is a multicast round on
// each interface, so it is measured in seconds and only ever runs once per peer.
const upnpDiscoverTimeout = 2 * time.Second

// externalAddr asks a router for the address it forwards inbound connections from,
// once per peer. It is best effort: a host with no UPnP gateway, or one that refuses
// to answer, simply contributes nothing and the LAN address stands alone.
func (p *Peer) externalAddr() string {
	p.externalOnce.Do(func() {
		quiet := log.Default.WithFilterLevel(log.Error)
		for _, device := range upnp.Discover(0, upnpDiscoverTimeout, quiet) {
			ip, err := device.GetExternalIPAddress()
			if err != nil || ip == nil || ip.IsUnspecified() {
				continue
			}
			p.externalAddrValue = ip.String()
			return
		}
	})
	return p.externalAddrValue
}
