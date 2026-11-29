// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"

	"github.com/pijalu/gittorent/internal/identity"
)

// discoveryTimeout bounds one discovery round in tests. Loopback answers in
// milliseconds; the bound exists so a broken traversal fails instead of hanging.
const discoveryTimeout = 10 * time.Second

// newNode starts a loopback DHT node that talks to nobody unless configured.
func newNode(t *testing.T, cfg Config) *Node {
	t.Helper()
	cfg.Timeout = discoveryTimeout
	node, err := New(cfg)
	if err != nil {
		t.Fatalf("start dht node: %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	return node
}

// nodePair returns a relay node and a client that bootstraps through it. Two
// nodes are the smallest network where a put has somewhere to go.
func nodePair(t *testing.T) (relay, client *Node) {
	t.Helper()
	relay = newNode(t, Config{})
	client = newNode(t, Config{Bootstrap: []string{relay.Addr()}})
	return relay, client
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), discoveryTimeout)
	t.Cleanup(cancel)
	return ctx
}

func TestPutAndItemAcrossLoopbackDHT(t *testing.T) {
	_, client := nodePair(t)
	key := newKey(t)
	item := Item{Sequence: 3, InfoHash: snapshotHash}
	if err := client.Put(testContext(t), key, item); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := client.Item(testContext(t), key.ID())
	if err != nil {
		t.Fatalf("Item: %v", err)
	}
	if got != item {
		t.Fatalf("Item = %+v, want %+v", got, item)
	}
}

func TestPutIsIdempotentAndRejectsRollback(t *testing.T) {
	_, client := nodePair(t)
	key := newKey(t)
	ctx := testContext(t)
	newest := Item{Sequence: 4, InfoHash: snapshotHash}
	if err := client.Put(ctx, key, newest); err != nil {
		t.Fatalf("first Put: %v", err)
	}
	// Republication of the same sequence is a no-op, not a conflict: a restarted
	// publisher converges instead of rewriting history (§9.3).
	if err := client.Put(ctx, key, newest); err != nil {
		t.Fatalf("republish Put: %v", err)
	}
	stale := Item{Sequence: 2, InfoHash: snapshotHash}
	if err := client.Put(ctx, key, stale); !errors.Is(err, ErrRollback) {
		t.Fatalf("rollback Put = %v, want ErrRollback", err)
	}
	got, err := client.Item(ctx, key.ID())
	if err != nil {
		t.Fatalf("Item: %v", err)
	}
	if got.Sequence != 4 {
		t.Fatalf("after a refused rollback the item is sequence %d, want 4", got.Sequence)
	}
}

func TestItemRejectsUnsignedItem(t *testing.T) {
	key := newKey(t)
	value, err := EncodeItem(Item{Sequence: 2, InfoHash: snapshotHash})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	var key32 [32]byte
	copy(key32[:], key.Public())
	// A node can answer with anything; an item with no signature must never
	// become a snapshot request (§9.4).
	hostile := hostileNode(t, krpc.Return{Bep44Return: krpc.Bep44Return{V: bencode.MustMarshal(value), K: key32, Seq: ptrInt64(2)}})
	client := newNode(t, Config{Bootstrap: []string{hostile.Addr()}})
	if _, err := client.Item(testContext(t), key.ID()); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("Item(unsigned) = %v, want ErrUnsigned", err)
	}
}

func TestItemRejectsForgedSignature(t *testing.T) {
	key := newKey(t)
	foreign := newKey(t)
	value, err := EncodeItem(Item{Sequence: 2, InfoHash: snapshotHash})
	if err != nil {
		t.Fatalf("EncodeItem: %v", err)
	}
	var sig [64]byte
	copy(sig[:], SignItem(foreign, 2, value))
	var key32 [32]byte
	copy(key32[:], key.Public())
	// Signed by a foreign key while claiming the repository key: the rendezvous
	// target matches, so only verification can tell (§9.10 criterion 2).
	hostile := hostileNode(t, krpc.Return{Bep44Return: krpc.Bep44Return{V: bencode.MustMarshal(value), K: key32, Sig: sig, Seq: ptrInt64(2)}})
	client := newNode(t, Config{Bootstrap: []string{hostile.Addr()}})
	if _, err := client.Item(testContext(t), key.ID()); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("Item(forged) = %v, want ErrUnsigned", err)
	}
}

// hostileNode answers every get query with the same return payload.
func hostileNode(t *testing.T, item krpc.Return) *Node {
	t.Helper()
	var node *Node
	node = newNode(t, Config{OnQuery: func(query *krpc.Msg, source net.Addr) bool {
		if query.A == nil || query.Q != "get" {
			return true
		}
		returnPayload := item
		reply := krpc.Msg{Y: "r", T: query.T, R: &returnPayload}
		data, err := bencode.Marshal(reply)
		if err != nil {
			t.Errorf("marshal hostile reply: %v", err)
			return false
		}
		if _, err := node.conn.WriteTo(data, source); err != nil {
			t.Errorf("write hostile reply: %v", err)
		}
		return false
	}})
	return node
}

func ptrInt64(v int64) *int64 { return &v }

func TestItemWithNoNodesIsBounded(t *testing.T) {
	node := newNode(t, Config{})
	key := newKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err := node.Item(ctx, key.ID())
	if !errors.Is(err, ErrNoItem) {
		t.Fatalf("Item with no peers = %v, want ErrNoItem", err)
	}
}

// TestItemReportsTheCallerStopNotNoItem proves a cancelled lookup is reported as
// cancellation, not as "no item": a caller that stops a fetch must never be told
// the repository does not exist, and the cache fallback above Item must never see
// a reason to answer a cancel.
func TestItemReportsTheCallerStopNotNoItem(t *testing.T) {
	node := newNode(t, Config{})
	key := newKey(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := node.Item(ctx, key.ID())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Item = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrNoItem) {
		t.Fatalf("cancelled Item = %v, which masquerades as %v", err, ErrNoItem)
	}
}

func TestPeersFindsAnnouncedAddress(t *testing.T) {
	relay, client := nodePair(t)
	stop, err := client.Announce(snapshotHash, 6881)
	if err != nil {
		t.Fatalf("Announce: %v", err)
	}
	defer stop()
	peers := waitPeers(t, client, snapshotHash, "127.0.0.1:6881")
	if len(peers) == 0 {
		t.Fatalf("Peers found none through %s", relay.Addr())
	}
	if peers[0] != "127.0.0.1:6881" {
		t.Fatalf("Peers = %v, want the announced 127.0.0.1:6881", peers)
	}
}

func TestAnnounceRejectsBadInfoHashAndPort(t *testing.T) {
	node := newNode(t, Config{})
	if _, err := node.Announce("not-a-hash", 6881); err == nil {
		t.Fatal("Announce accepted a malformed info-hash")
	}
	if _, err := node.Announce(snapshotHash, 0); err == nil {
		t.Fatal("Announce accepted port 0")
	}
}

func TestFromEnvHonoursOffSwitch(t *testing.T) {
	t.Setenv(EnvDHT, "off")
	if !Off() {
		t.Fatal("Off() = false with GOT_DHT=off")
	}
	if _, err := FromEnv(); !errors.Is(err, ErrDiscoveryOff) {
		t.Fatalf("FromEnv = %v, want ErrDiscoveryOff", err)
	}
	t.Setenv(EnvDHT, "")
	t.Setenv(EnvBootstrap, " 127.0.0.1:6881 , 127.0.0.1:6882 ")
	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if len(cfg.Bootstrap) != 2 || cfg.Bootstrap[1] != "127.0.0.1:6882" {
		t.Fatalf("FromEnv bootstrap = %v, want two addresses", cfg.Bootstrap)
	}
	if cfg.GlobalBootstrap {
		t.Fatal("FromEnv kept the global bootstrap despite an explicit list")
	}
}

var _ = identity.Generate

// waitPeers polls a peer lookup until want shows up or the deadline passes:
// announce_peer and get_peers are asynchronous in a real swarm too.
func waitPeers(t *testing.T, node *Node, infoHash, want string) []string {
	t.Helper()
	deadline := time.Now().Add(discoveryTimeout)
	var peers []string
	for {
		var err error
		peers, err = node.Peers(testContext(t), infoHash)
		if err != nil {
			t.Fatalf("Peers: %v", err)
		}
		for _, peer := range peers {
			if peer == want {
				return peers
			}
		}
		if time.Now().After(deadline) {
			return peers
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestNodeStaysOnLoopbackUnlessConfigured proves discovery never silently dials
// a public router in tests: the default listen address is loopback and an
// unconfigured node has no starting nodes at all.
func TestNodeStaysOnLoopbackUnlessConfigured(t *testing.T) {
	node := newNode(t, Config{})
	host, _, err := net.SplitHostPort(node.Addr())
	if err != nil {
		t.Fatalf("split node address %q: %v", node.Addr(), err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Fatalf("default dht listen address is %q, which is not loopback", host)
	}
	nodes, err := node.srv.TraversalStartingNodes()
	// An unconfigured node has nothing to bootstrap from, which the library
	// reports either as an empty set or as an explicit "no initial nodes".
	if err == nil && len(nodes) != 0 {
		t.Fatalf("an unconfigured node bootstraps from %d nodes, want none", len(nodes))
	}
	if err != nil && !strings.Contains(err.Error(), "no initial nodes") {
		t.Fatalf("starting nodes: %v", err)
	}
}

// TestItemRejectsOversizedValue covers the hostile-value bound: a node cannot
// hand back an item large enough to be treated as content.
func TestItemRejectsOversizedValue(t *testing.T) {
	key := newKey(t)
	huge := append([]byte("v1|"+snapshotHash), make([]byte, 900)...)
	var key32 [32]byte
	copy(key32[:], key.Public())
	var sig [64]byte
	// Properly signed, so the value bound is what rejects it, not the signature.
	copy(sig[:], SignItem(key, 2, huge))
	hostile := hostileNode(t, krpc.Return{Bep44Return: krpc.Bep44Return{V: bencode.MustMarshal(huge), K: key32, Sig: sig, Seq: ptrInt64(2)}})
	client := newNode(t, Config{Bootstrap: []string{hostile.Addr()}})
	if _, err := client.Item(testContext(t), key.ID()); !errors.Is(err, ErrBadItem) {
		t.Fatalf("Item(oversized) = %v, want ErrBadItem", err)
	}
}
