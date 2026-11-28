// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"net"
	"sync"
	"time"

	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/peer-store"
)

// peerLifetime bounds how long an announced peer is handed out. A seeder
// re-announces every 30 minutes (plan.md §9.3), so an hour tolerates one missed
// round without advertising a peer that has been gone for a long time.
const peerLifetime = time.Hour

// memoryPeerStore remembers announced peers per info-hash.
//
// It exists instead of the upstream in-memory store because that one keys
// entries by the raw IP bytes and then decodes them as "ip:port", which returns
// addresses that were never announced. Announcements are the only thing keeping
// a serverless fetch alive, so they are stored literally here.
type memoryPeerStore struct {
	mu    sync.Mutex
	peers map[peer_store.InfoHash]map[string]peerEntry
}

type peerEntry struct {
	addr     krpc.NodeAddr
	announce time.Time
}

var _ peer_store.Interface = (*memoryPeerStore)(nil)

func newPeerStore() *memoryPeerStore {
	return &memoryPeerStore{peers: make(map[peer_store.InfoHash]map[string]peerEntry)}
}

// AddPeer records one announcement, keyed by its dialable address.
func (s *memoryPeerStore) AddPeer(infoHash peer_store.InfoHash, addr krpc.NodeAddr) {
	if addr.IP == nil || addr.Port <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byHash := s.peers[infoHash]
	if byHash == nil {
		byHash = make(map[string]peerEntry)
		s.peers[infoHash] = byHash
	}
	key := net.JoinHostPort(addr.IP.String(), itoa(addr.Port))
	byHash[key] = peerEntry{addr: krpc.NodeAddr{IP: append(net.IP(nil), addr.IP...), Port: addr.Port}, announce: time.Now()}
}

// GetPeers returns the live announcements for one info-hash.
func (s *memoryPeerStore) GetPeers(infoHash peer_store.InfoHash) []krpc.NodeAddr {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := make([]krpc.NodeAddr, 0, len(s.peers[infoHash]))
	for key, entry := range s.peers[infoHash] {
		if now.Sub(entry.announce) > peerLifetime {
			delete(s.peers[infoHash], key)
			continue
		}
		out = append(out, entry.addr)
	}
	return out
}

// itoa renders a port without dragging strconv through this file's imports.
func itoa(port int) string {
	const digits = "0123456789"
	if port == 0 {
		return "0"
	}
	var buf [6]byte
	i := len(buf)
	for port > 0 {
		i--
		buf[i] = digits[port%10]
		port /= 10
	}
	return string(buf[i:])
}
