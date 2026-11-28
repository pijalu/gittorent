// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package testigd is a test-only UPnP Internet Gateway Device: the smallest gateway a
// client can discover, ask for its external address, and request a port mapping from.
//
// It exists to prove one claim that no unit test can reach: that a publisher behind a
// NAT asks its router for a mapping and becomes reachable without the user touching the
// router. A real router is not available in CI, so this one is: it answers the SSDP
// search, serves a device description, speaks the WANIPConnection SOAP control that
// github.com/anacrolix/upnp expects, and — the part that makes the test honest —
// installs a real forwarding rule when it is asked to map a port, through the
// Forwarder it is given.
//
// Nothing here ships in either binary; it is imported by tests and by the
// testigd command the end-to-end scripts run inside a network namespace.
package testigd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Device types this gateway answers for. Only version 1 is advertised, because the
// description below describes a version 1 device tree.
const (
	deviceType = "urn:schemas-upnp-org:device:InternetGatewayDevice:1"
	serviceURN = "urn:schemas-upnp-org:service:WANIPConnection:1"

	// ssdpGroup and ssdpPort are fixed by the UPnP specification.
	ssdpGroup = "239.255.255.250"
	ssdpPort  = 1900

	controlPath = "/control"
	descPath    = "/rootDesc.xml"
)

// Mapping is one port mapping the gateway was asked to install.
type Mapping struct {
	Protocol       string
	ExternalPort   int
	InternalPort   int
	InternalClient string
}

// Forwarder installs and removes the actual forwarding rule. A gateway that only
// remembers mappings is a mock; a gateway that changes the network is a router, and
// that is what the end-to-end test needs.
type Forwarder interface {
	Add(protocol string, externalPort, internalPort int, internalClient string) error
	Delete(protocol string, externalPort int) error
}

// Options configures a Gateway. The zero value is not usable: an external IP and a
// listen address are required.
type Options struct {
	// ExternalIP is what GetExternalIPAddress reports: the address the world reaches
	// the gateway on.
	ExternalIP net.IP
	// ListenAddr is where the description and control endpoints are served, in
	// host:port form with port 0 allowed.
	ListenAddr string
	// AdvertiseHost is the host peers are told to fetch the description from. It
	// defaults to the host part of ListenAddr.
	AdvertiseHost string
	// SSDPInterface is the name of the interface to join the SSDP group on, e.g.
	// "lan0". Empty means every multicast-capable interface.
	SSDPInterface string
	// Forwarder receives the mappings. Nil records them without touching the network.
	Forwarder Forwarder
	// UUID identifies the device in USN and UDN. Stable default used when empty.
	UUID string
	// Logf, when set, receives one line per handled request.
	Logf func(format string, args ...any)
}

// Gateway is a running (or startable) Internet Gateway Device.
type Gateway struct {
	opts Options

	mut      sync.Mutex
	mappings []Mapping

	listener net.Listener
	server   *http.Server
	ssdp     net.PacketConn
	started  bool
}

// New validates the options and returns a gateway that has not started yet.
func New(opts Options) (*Gateway, error) {
	if opts.ExternalIP == nil || opts.ExternalIP.IsUnspecified() {
		return nil, errors.New("testigd: an external IP is required")
	}
	if opts.ListenAddr == "" {
		return nil, errors.New("testigd: a listen address is required")
	}
	if opts.UUID == "" {
		opts.UUID = "8f2c1d3a-6b7e-4a51-9c2f-1d0e9a7b3c55"
	}
	if opts.AdvertiseHost == "" {
		host, _, err := net.SplitHostPort(opts.ListenAddr)
		if err != nil {
			return nil, fmt.Errorf("testigd: listen address: %w", err)
		}
		opts.AdvertiseHost = host
	}
	return &Gateway{opts: opts}, nil
}

// Start binds the HTTP and SSDP sockets and serves them until ctx is cancelled.
// It returns once both sockets are listening, so a test can use the gateway
// immediately; the serving continues in the background.
func (g *Gateway) Start(ctx context.Context) error {
	if g.started {
		return errors.New("testigd: already started")
	}
	listener, err := net.Listen("tcp", g.opts.ListenAddr)
	if err != nil {
		return fmt.Errorf("testigd: listen: %w", err)
	}
	g.listener = listener
	g.server = &http.Server{Handler: g, ReadHeaderTimeout: 5 * time.Second}
	g.started = true
	go func() {
		if serveErr := g.server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			g.logf("http serve: %v", serveErr)
		}
	}()
	if err := g.startSSDP(); err != nil {
		// Discovery is how a client finds a gateway; without it the gateway is
		// unreachable in practice even though its control endpoint works.
		_ = g.server.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		g.close()
	}()
	return nil
}

// Addr returns the HTTP address the gateway is listening on, in host:port form.
func (g *Gateway) Addr() string {
	if g.listener == nil {
		return ""
	}
	return g.listener.Addr().String()
}

// Location is the description URL advertised over SSDP.
func (g *Gateway) Location() string {
	_, port, err := net.SplitHostPort(g.Addr())
	if err != nil {
		return ""
	}
	return "http://" + net.JoinHostPort(g.opts.AdvertiseHost, port) + descPath
}

// ExternalIP is the address the gateway reports and announces.
func (g *Gateway) ExternalIP() net.IP { return g.opts.ExternalIP }

// Mappings returns the mappings installed so far, oldest first.
func (g *Gateway) Mappings() []Mapping {
	g.mut.Lock()
	defer g.mut.Unlock()
	return append([]Mapping(nil), g.mappings...)
}

func (g *Gateway) close() {
	if g.server != nil {
		_ = g.server.Close()
	}
	if g.ssdp != nil {
		_ = g.ssdp.Close()
	}
}

func (g *Gateway) logf(format string, args ...any) {
	if g.opts.Logf != nil {
		g.opts.Logf(format, args...)
	}
}

// startSSDP joins the SSDP group and answers searches in the background.
func (g *Gateway) startSSDP() error {
	group := &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: ssdpPort}
	var ifi *net.Interface
	if g.opts.SSDPInterface != "" {
		var err error
		ifi, err = net.InterfaceByName(g.opts.SSDPInterface)
		if err != nil {
			return fmt.Errorf("testigd: ssdp interface: %w", err)
		}
	}
	conn, err := net.ListenMulticastUDP("udp4", ifi, group)
	if err != nil {
		return fmt.Errorf("testigd: ssdp listen: %w", err)
	}
	g.ssdp = conn
	go g.serveSSDP(conn)
	return nil
}

func (g *Gateway) serveSSDP(conn net.PacketConn) {
	buf := make([]byte, 4096)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				g.logf("ssdp read: %v", err)
			}
			return
		}
		reply := SSDPReply(string(buf[:n]), g.Location(), g.opts.UUID)
		if reply == "" {
			continue
		}
		if _, err := conn.WriteTo([]byte(reply), from); err != nil {
			g.logf("ssdp write: %v", err)
			return
		}
		g.logf("ssdp: answered M-SEARCH from %s", from)
	}
}

// SSDPReply returns the response to an M-SEARCH request, or "" when the search is not
// for this device type. It is a pure function so the wire format can be tested without
// a network, and it echoes the searched device type because the client compares it
// verbatim and discards anything else.
func SSDPReply(request, location, uuid string) string {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(request)), "M-SEARCH") {
		return ""
	}
	searchType := headerValue(request, "ST")
	if searchType != deviceType {
		return ""
	}
	lines := []string{
		"HTTP/1.1 200 OK",
		"CACHE-CONTROL: max-age=120",
		"EXT:",
		"ST: " + searchType,
		"USN: uuid:" + uuid + "::" + searchType,
		"LOCATION: " + location,
		"SERVER: testigd/1.0 UPnP/1.1",
		"",
		"",
	}
	return strings.Join(lines, "\r\n")
}

// headerValue returns the value of a header in a raw request, case-insensitively.
func headerValue(request, name string) string {
	for _, line := range strings.Split(request, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || !strings.EqualFold(strings.TrimSpace(key), name) {
			continue
		}
		return strings.TrimSpace(value)
	}
	return ""
}
