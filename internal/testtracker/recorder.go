// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testtracker

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

// Recorder is a tracker that records every announce event and hands out the
// live swarm, so a test can observe what announcing actually did — who
// started, who completed, who stopped — and let a consumer find the publisher
// through the tracker alone. It is the dynamic counterpart to Server, which
// answers a fixed peer list; Recorder's swarm is whoever announced last
// without stopping, exactly a real tracker's.
type Recorder struct {
	mu     sync.Mutex
	events []RecordedEvent
	swarms map[string]map[string]swarmPeer // raw info-hash -> peer id -> peer

	srv *httptest.Server
}

// RecordedEvent is one announce the tracker accepted.
type RecordedEvent struct {
	// InfoHashHex is the announced torrent, hex encoded for comparability
	// with the info-hashes got prints and stores.
	InfoHashHex string
	// PeerID identifies the announcing client; two distinct IDs mean two
	// distinct processes joined the swarm.
	PeerID string
	// Event is the announce event as sent: "started", "completed",
	// "stopped", or "" for a periodic announce.
	Event string
	// Port is the announcing client's listen port, and Addr the source
	// address of the announce itself.
	Port int
	Addr string
	// Left is the client's remaining bytes: zero marks a seeder.
	Left int64
}

// swarmPeer is one live member of one swarm.
type swarmPeer struct {
	ip     string
	port   int
	seeded bool
}

// NewRecorder starts a recorder on a loopback port.
func NewRecorder() (*Recorder, error) {
	r := &Recorder{swarms: make(map[string]map[string]swarmPeer)}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	return r, nil
}

// URL is the announce URL clients configure, one tier with one tracker.
func (r *Recorder) URL() string { return r.srv.URL + "/announce" }

// Close stops the HTTP server. Recorded events stay readable, so a caller
// may close late in cleanup and still assert on what was captured.
func (r *Recorder) Close() { r.srv.Close() }

// Events returns every announce the recorder accepted for one torrent,
// oldest first. The info-hash is the hex form got prints.
func (r *Recorder) Events(infoHashHex string) []RecordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []RecordedEvent
	for _, ev := range r.events {
		if ev.InfoHashHex == infoHashHex {
			out = append(out, ev)
		}
	}
	return out
}

// Started reports how many distinct peers announced started for one torrent.
func (r *Recorder) Started(infoHashHex string) int {
	return r.distinctPeers(infoHashHex, "started")
}

// Stopped reports how many distinct peers announced stopped for one torrent.
func (r *Recorder) Stopped(infoHashHex string) int {
	return r.distinctPeers(infoHashHex, "stopped")
}

func (r *Recorder) distinctPeers(infoHashHex, event string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := make(map[string]bool)
	for _, ev := range r.events {
		if ev.InfoHashHex == infoHashHex && ev.Event == event {
			seen[ev.PeerID] = true
		}
	}
	return len(seen)
}

// Peers reports the distinct peer IDs that announced for one torrent at all,
// any event, first-seen order.
func (r *Recorder) Peers(infoHashHex string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := make(map[string]bool)
	var out []string
	for _, ev := range r.events {
		if ev.InfoHashHex == infoHashHex && !seen[ev.PeerID] {
			seen[ev.PeerID] = true
			out = append(out, ev.PeerID)
		}
	}
	return out
}

// Swarms returns every info-hash the recorder ever heard about, hex encoded.
func (r *Recorder) Swarms() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := make(map[string]bool)
	var out []string
	for _, ev := range r.events {
		if !seen[ev.InfoHashHex] {
			seen[ev.InfoHashHex] = true
			out = append(out, ev.InfoHashHex)
		}
	}
	return out
}

// serve is the only endpoint: BEP 3 announce on /announce, compact peers.
func (r *Recorder) serve(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/announce" {
		http.NotFound(w, req)
		return
	}
	q := req.URL.Query()
	infoHash := q.Get("info_hash")
	if len(infoHash) != 20 {
		http.Error(w, "invalid info_hash length", http.StatusBadRequest)
		return
	}
	event := q.Get("event")
	ev := RecordedEvent{
		InfoHashHex: hex.EncodeToString([]byte(infoHash)),
		PeerID:      q.Get("peer_id"),
		Event:       event,
		Port:        atoiDefault(q.Get("port")),
		Addr:        sourceHost(req),
		Left:        atoi64Default(q.Get("left")),
	}

	r.mu.Lock()
	r.events = append(r.events, ev)
	swarm, ok := r.swarms[infoHash]
	if !ok {
		swarm = make(map[string]swarmPeer)
		r.swarms[infoHash] = swarm
	}
	// A stopped announce removes the peer; every other event joins or
	// refreshes it. The announced port plus the request's source address is
	// the endpoint other clients dial, exactly what a real tracker does.
	if event == "stopped" {
		delete(swarm, ev.PeerID)
	} else if ev.PeerID != "" {
		swarm[ev.PeerID] = swarmPeer{ip: ev.Addr, port: ev.Port, seeded: ev.Left == 0}
	}
	// Compact peers for the announcer: every other live member of this
	// swarm, 4-byte IPv4 plus 2-byte port each.
	var compact []byte
	seeders, leechers := 0, 0
	for id, p := range swarm {
		if p.seeded {
			seeders++
		} else {
			leechers++
		}
		if id == ev.PeerID {
			continue
		}
		ip := net.ParseIP(p.ip).To4()
		if ip == nil {
			continue
		}
		entry := make([]byte, 6)
		copy(entry[:4], ip)
		binary.BigEndian.PutUint16(entry[4:], uint16(p.port))
		compact = append(compact, entry...)
	}
	r.mu.Unlock()

	// Bencoded reply, keys sorted as BEP 3 asks. The compact peers are the
	// CONTENT of the peers string: they sit between the length prefix and
	// the dict's closing "e", or every client fails to decode the whole
	// reply and the swarm is silently lost (bencode has no trailer).
	head := fmt.Sprintf("d8:completei%de10:incompletei%de8:intervali120e5:peers%d:", seeders, leechers, len(compact))
	body := make([]byte, 0, len(head)+len(compact)+1)
	body = append(body, head...)
	body = append(body, compact...)
	body = append(body, 'e')
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write(body)
}

// sourceHost is the host part of the announce's source address: the address
// other clients should dial, per BEP 3's default tracker behavior.
func sourceHost(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return strings.Trim(req.RemoteAddr, "[]")
	}
	return host
}

func atoiDefault(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func atoi64Default(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
