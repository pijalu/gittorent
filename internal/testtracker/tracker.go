// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package testtracker is a test-only BitTorrent tracker (BEP-3) and torrent rewriter.
//
// It exists to answer one question honestly: does a client that is not this codebase
// exchange pieces with a `got` seeder? `got` never needs a tracker — peers come from the
// DHT, from hints in a link, or from PEX — but every mainstream client supports one, and
// a tracker is the smallest way to hand an independent client a peer without also
// requiring public infrastructure in a test.
//
// The rewriter adds an announce URL to a published torrent while leaving the info
// dictionary byte-identical, because the info-hash is what the seeder keys its data on:
// touching it would make the torrent describe something the seeder is not serving.
package testtracker

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Server is a tracker answering announces with a fixed peer list.
type Server struct {
	peers []string

	mut       sync.Mutex
	announces int

	listener net.Listener
	server   *http.Server
}

// New returns a tracker that will answer every announce with peers.
func New(peers []string) *Server {
	return &Server{peers: append([]string(nil), peers...)}
}

// Start binds and serves until ctx is cancelled. It returns once the socket is open.
func (s *Server) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return fmt.Errorf("testtracker: listen: %w", err)
	}
	s.listener = listener
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := s.server.Serve(listener); err != nil && !strings.Contains(err.Error(), "closed") {
			fmt.Println("testtracker:", err)
		}
	}()
	go func() {
		<-ctx.Done()
		_ = s.server.Close()
	}()
	return nil
}

// Port returns the port the tracker listens on.
func (s *Server) Port() (int, error) {
	if s.listener == nil {
		return 0, fmt.Errorf("testtracker: not started")
	}
	_, port, err := net.SplitHostPort(s.listener.Addr().String())
	if err != nil {
		return 0, err
	}
	var n int
	_, err = fmt.Sscanf(port, "%d", &n)
	return n, err
}

// Announces returns how many announces the tracker answered, which is how a test knows
// its peer list was actually used rather than the torrent carrying it.
func (s *Server) Announces() int {
	s.mut.Lock()
	defer s.mut.Unlock()
	return s.announces
}

// ServeHTTP answers /announce with the configured peers and refuses anything else.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/announce" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("info_hash") == "" {
		http.Error(w, "missing info_hash", http.StatusBadRequest)
		return
	}
	s.mut.Lock()
	s.announces++
	s.mut.Unlock()

	body, err := AnnounceResponse(s.peers, r.URL.Query().Get("compact") != "0")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write(body)
}

// AnnounceResponse encodes a BEP-3 announce response. With compact set the peers are the
// 6-byte form every client prefers; otherwise they are a bencoded list of dictionaries.
//
// The bencoding is written by hand because the payload is four keys wide, and a tracker
// that reorders dict keys would be rejected by clients that check canonical form.
func AnnounceResponse(peers []string, compact bool) ([]byte, error) {
	if compact {
		var out []byte
		for _, peer := range peers {
			packed, err := compactPeer(peer)
			if err != nil {
				return nil, err
			}
			out = append(out, packed...)
		}
		return []byte("d8:completei" + itoa(len(peers)) + "e10:incompletei0e8:intervali60e5:peers" +
			lenPrefixed(out) + "e"), nil
	}
	var list strings.Builder
	for _, peer := range peers {
		host, port, err := net.SplitHostPort(peer)
		if err != nil {
			return nil, err
		}
		list.WriteString("d2:ip" + lenPrefixed([]byte(host)) + "4:porti" + port + "ee")
	}
	return []byte("d8:completei" + itoa(len(peers)) + "e10:incompletei0e8:intervali60e5:peersl" +
		list.String() + "ee"), nil
}

// compactPeer packs one host:port into the 4-byte address plus 2-byte port form.
func compactPeer(peer string) ([]byte, error) {
	host, port, err := net.SplitHostPort(peer)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("testtracker: %q is not an IPv4 address", host)
	}
	var n int
	if _, err := fmt.Sscanf(port, "%d", &n); err != nil || n <= 0 || n > 65535 {
		return nil, fmt.Errorf("testtracker: %q has no usable port", peer)
	}
	out := make([]byte, 6)
	copy(out, ip.To4())
	binary.BigEndian.PutUint16(out[4:], uint16(n))
	return out, nil
}

// SortedPeers returns the peers in a stable order, so a test's output does not depend on
// map iteration.
func SortedPeers(peers []string) []string {
	out := append([]string(nil), peers...)
	sort.Strings(out)
	return out
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }

func lenPrefixed(b []byte) string { return itoa(len(b)) + ":" + string(b) }
