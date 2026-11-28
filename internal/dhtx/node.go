// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/dht/v2/krpc"
	peer_store "github.com/anacrolix/dht/v2/peer-store"
	"github.com/anacrolix/dht/v2/traversal"
	"github.com/anacrolix/log"
	"github.com/anacrolix/torrent/bencode"

	"github.com/pijalu/gittorent/internal/logx"
	"github.com/pijalu/gittorent/internal/torrentx"
)

// DefaultTimeout bounds one discovery round when the caller supplies none.
const DefaultTimeout = 15 * time.Second

// DefaultListenAddr is the loopback default, so a node built with an empty Config
// stays on the host. Command-line constructors use PublicListenAddr instead: a DHT
// node that only listened on loopback could not answer another machine, and
// answering other machines is what a distributed protocol is for.
const DefaultListenAddr = "127.0.0.1:0"

// PublicListenAddr binds every interface on a random port, which is what a seeder
// or a resolver on a real network needs.
const PublicListenAddr = ":0"

// peerQuiet is how long a peer lookup waits for more peers once it has some.
const peerQuiet = 750 * time.Millisecond

// Config describes one DHT node.
type Config struct {
	// ListenAddr is the UDP listen address; empty means DefaultListenAddr. A node
	// bound to a loopback address can only talk to peers on this machine, because
	// its datagrams leave with a loopback source address: command-line
	// constructors therefore pass PublicListenAddr and tests pass loopback.
	ListenAddr string
	// Bootstrap lists DHT node addresses ("host:port") to seed the routing
	// table. It is the whole configuration a private or offline network needs.
	Bootstrap []string
	// GlobalBootstrap falls back to the public DHT routers when Bootstrap is
	// empty. Without it an empty Bootstrap means a node that talks to nobody,
	// which is what the offline tests want.
	GlobalBootstrap bool
	// Store overrides where the node keeps BEP-44 items. Tests use it to plant
	// a hostile item; production leaves it nil for the in-memory default.
	Store bep44.Store
	// Exp is how long a stored item survives without republication. Zero means
	// ItemExpiry, matching the BEP-44 "about two hours" guidance (§9.3).
	Exp time.Duration
	// PeerStore keeps announced peers. It defaults to an in-memory store,
	// because a nil store makes the node silently accept and drop announces.
	PeerStore peer_store.Interface
	// OnQuery observes or overrides incoming queries. Returning false suppresses
	// the default handler, which is how the tests stand in a hostile node.
	OnQuery func(query *krpc.Msg, source net.Addr) bool
	// Passive stops the node answering queries.
	Passive bool
	// Timeout bounds one discovery round when the caller's context has none.
	Timeout time.Duration
}

// Node is a DHT participant: it publishes mutable items and can announce and
// look up torrent peers. It never holds a copy of anything it did not verify.
type Node struct {
	srv     *dht.Server
	conn    net.PacketConn
	timeout time.Duration
	// bootstrap reports that this node has somewhere to learn peers from, which
	// decides whether an operation that reached nobody is worth retrying.
	bootstrap bool
}

// New starts a DHT node. The socket is created before the server so a caller
// that wants a deterministic address can name one.
func New(cfg Config) (*Node, error) {
	addr := cfg.ListenAddr
	if addr == "" {
		addr = DefaultListenAddr
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("resolve dht listen address %q: %w", addr, err)
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("listen on dht address %q: %w", addr, err)
	}
	starting, err := startingNodes(cfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	srv, err := dht.NewServer(&dht.ServerConfig{
		Conn:          conn,
		StartingNodes: starting,
		Store:         cfg.Store,
		Exp:           expOrZero(cfg.Exp),
		PeerStore:     peerStore(cfg.PeerStore),
		OnQuery:       cfg.OnQuery,
		// Without an explicit DefaultWant a node filters every peer value out
		// of get_peers replies, which looks like an empty swarm.
		DefaultWant: []krpc.Want{krpc.WantNodes, krpc.WantNodes6},
		Passive:     cfg.Passive,
		// Republication is idempotent, so the library reports benign per-node
		// races on every refresh (a CAS mismatch when this sequence is already
		// stored, a timeout from a node that went away). Those are warnings about
		// one of many nodes, and the operation reports its own outcome: keep the
		// user's terminal for what this program decided, and let only real errors
		// through.
		Logger: logx.Logger(),
	})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("start dht server: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Node{
		srv:       srv,
		conn:      conn,
		timeout:   timeout,
		bootstrap: len(cfg.Bootstrap) > 0 || cfg.GlobalBootstrap,
	}, nil
}

// peerStore keeps announces; an explicit store is used as-is.
func peerStore(store peer_store.Interface) peer_store.Interface {
	if store != nil {
		return store
	}
	return newPeerStore()
}

// ItemExpiry is how long an item stays retrievable without republication.
const ItemExpiry = 2 * time.Hour

// expOrZero defaults the store expiry: an unset duration would expire every item
// immediately, which reads as "the DHT lost the item".
func expOrZero(exp time.Duration) time.Duration {
	if exp <= 0 {
		return ItemExpiry
	}
	return exp
}

// startingNodes turns the configured bootstrap addresses into a getter the DHT
// server calls when its routing table is empty.
func startingNodes(cfg Config) (dht.StartingNodesGetter, error) {
	addrs, err := parseBootstrap(cfg.Bootstrap)
	if err != nil {
		return nil, err
	}
	global := cfg.GlobalBootstrap
	if len(addrs) > 0 {
		global = false
	}
	return func() ([]dht.Addr, error) {
		if !global {
			return addrs, nil
		}
		return dht.GlobalBootstrapAddrs("udp")
	}, nil
}

func parseBootstrap(hostPorts []string) ([]dht.Addr, error) {
	addrs := make([]dht.Addr, 0, len(hostPorts))
	for _, hostPort := range hostPorts {
		udpAddr, err := net.ResolveUDPAddr("udp", hostPort)
		if err != nil {
			return nil, fmt.Errorf("resolve dht bootstrap node %q: %w", hostPort, err)
		}
		addrs = append(addrs, dht.NewAddr(udpAddr))
	}
	return addrs, nil
}

// Addr is the node's UDP address, which is what a peer configures as bootstrap.
func (n *Node) Addr() string { return n.conn.LocalAddr().String() }

// Close stops the server and releases the socket.
func (n *Node) Close() error {
	n.srv.Close()
	return n.conn.Close()
}

// Server exposes the underlying DHT server for callers that need raw queries.
func (n *Node) Server() *dht.Server { return n.srv }

// reply is one item observed at the target, before any validation.
type reply struct {
	seq   int64
	value []byte
	key   [32]byte
	sig   [64]byte
	from  string
}

// Item resolves the newest valid item for a repository ID. Invalid items (wrong
// key, wrong salt, bad signature, bad value) are never returned: they only
// contribute to the error text when nothing valid was found.
func (n *Node) Item(ctx context.Context, repoID string) (Item, error) {
	target, pub, err := TargetForRepoID(repoID)
	if err != nil {
		return Item{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	ctx = log.ContextWithLogger(ctx, quietLogger())
	// A traversal started from a cold routing table stalls without asking anybody,
	// which would be reported as "no item" although the node had simply not learned
	// a peer yet. Retry while the caller's context allows.
	for attempt := 0; ; attempt++ {
		replies, err := n.replies(ctx, target)
		if len(replies) > 0 {
			return selectItem(pub, replies)
		}
		if !n.retry(ctx, attempt) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				// The lookup stopped because the caller stopped it: report the stop
				// itself, not "no item", so a cancelled or expired fetch is never
				// mistaken for a repository that does not exist.
				return Item{}, ctxErr
			}
			if err != nil {
				return Item{}, fmt.Errorf("%w: %w", ErrNoItem, err)
			}
			return Item{}, fmt.Errorf("%w: no dht node reachable for %s; configure GOT_DHT_BOOTSTRAP",
				ErrNoItem, repoID)
		}
	}
}

// replies traverses the DHT toward target and collects every item it is shown.
// Collecting rather than taking the first answer is what makes equivocation and
// rollback detectable locally.
func (n *Node) replies(ctx context.Context, target bep44.Target) ([]reply, error) {
	observed := make(chan reply, 32)
	op := traversal.Start(traversal.OperationInput{
		Alpha:  15,
		Target: krpc.ID(target),
		DoQuery: func(ctx context.Context, addr krpc.NodeAddr) traversal.QueryResult {
			res := n.queryGet(ctx, addr, target, observed)
			return res
		},
		NodeFilter: n.srv.TraversalNodeFilter,
	})
	nodes, err := n.srv.TraversalStartingNodes()
	if err != nil {
		op.Stop()
		return nil, err
	}
	op.AddNodes(nodes)
	var replies []reply
	for {
		select {
		case <-op.Stalled():
			// A traversal stalls when the answers stop arriving, which is not the same
			// moment as "every node has answered": two nodes holding different items can
			// reply a few milliseconds apart, and the second answer is exactly what proves
			// equivocation. Keep the channel open for a short grace period so a late answer
			// is still seen, instead of concluding from whichever reply arrived first.
			op.Stop()
			return append(replies, drainReplies(ctx, observed)...), nil
		case r := <-observed:
			replies = append(replies, r)
		case <-ctx.Done():
			op.Stop()
			return replies, ctx.Err()
		}
	}
}

// replyGrace is how long a finished traversal keeps listening for answers that were
// already in flight. It only delays a lookup that has stopped making progress, so it
// costs nothing on a healthy network and is what makes equivocation detection reliable
// on a loaded one.
const replyGrace = 300 * time.Millisecond

// drainReplies collects answers that arrive within the grace period.
func drainReplies(ctx context.Context, observed <-chan reply) []reply {
	timer := time.NewTimer(replyGrace)
	defer timer.Stop()
	var late []reply
	for {
		select {
		case r := <-observed:
			late = append(late, r)
			if !timer.Stop() {
				<-timer.C
			}
			timer.Reset(replyGrace)
		case <-timer.C:
			return late
		case <-ctx.Done():
			return late
		}
	}
}

// queryGet issues one get query and forwards any item it carries.
func (n *Node) queryGet(ctx context.Context, addr krpc.NodeAddr, target bep44.Target,
	observed chan<- reply,
) traversal.QueryResult {
	res := n.srv.Get(ctx, dht.NewAddr(addr.UDP()), target, nil, dht.QueryRateLimiting{})
	if err := res.ToError(); err == nil {
		if r := res.Reply.R; r != nil && r.V != nil && r.Seq != nil {
			select {
			case observed <- reply{
				seq:   *r.Seq,
				value: append([]byte(nil), r.V...),
				key:   r.K,
				sig:   r.Sig,
				from:  addr.String(),
			}:
			case <-ctx.Done():
			}
		}
	}
	tqr := res.TraversalQueryResult(addr)
	// BEP-5 tokens are binary strings; keeping only string tokens avoids
	// announcing or putting to nodes whose token we cannot reuse.
	tqr.ClosestData, _ = tqr.ClosestData.(string)
	if tqr.ClosestData == nil {
		tqr.ResponseFrom = nil
	}
	return tqr
}

// selectItem validates replies and picks the newest sequence, rejecting
// equivocation (one sequence, two info-hashes) outright.
func selectItem(pub []byte, replies []reply) (Item, error) {
	var valid []Item
	var rejected []error
	for _, r := range replies {
		item, err := validateReply(pub, r)
		if err != nil {
			rejected = append(rejected, err)
			continue
		}
		valid = append(valid, item)
	}
	if len(valid) == 0 {
		if len(rejected) > 0 {
			return Item{}, fmt.Errorf("%w: %w", ErrNoItem, errors.Join(rejected...))
		}
		return Item{}, ErrNoItem
	}
	bySeq := make(map[int64]string, len(valid))
	for _, item := range valid {
		if prev, ok := bySeq[item.Sequence]; ok && prev != item.InfoHash {
			return Item{}, fmt.Errorf("%w: sequence %d names both %s and %s",
				ErrEquivocation, item.Sequence, prev, item.InfoHash)
		}
		bySeq[item.Sequence] = item.InfoHash
	}
	newest := valid[0]
	for _, item := range valid[1:] {
		if item.Sequence > newest.Sequence {
			newest = item
		}
	}
	return newest, nil
}

// validateReply turns one observed item into a verified Item or an explanation.
func validateReply(pub []byte, r reply) (Item, error) {
	if !bytes.Equal(r.key[:], pub) {
		return Item{}, fmt.Errorf("%w: item from %s claims key %x", ErrUnsigned, r.from, r.key)
	}
	// A get reply carries the bencoded value, so the signature covers the
	// encoded form: decode first, then re-encode inside the signing buffer.
	var value []byte
	if err := bencode.Unmarshal(r.value, &value); err != nil {
		return Item{}, fmt.Errorf("%w: item from %s carries an undecodable value: %v", ErrBadItem, r.from, err)
	}
	if !VerifyItem(pub, r.seq, value, r.sig[:]) {
		return Item{}, fmt.Errorf("%w: item from %s carries a bad signature", ErrUnsigned, r.from)
	}
	item, err := DecodeItem(value)
	if err != nil {
		return Item{}, err
	}
	item.Sequence = r.seq
	return item, nil
}

// Announce advertises the torrent port holding infoHash until the returned stop
// function is called. Announcing is optional by design (§9.3): a node that does
// not announce is simply not discoverable.
func (n *Node) Announce(infoHash string, port int) (func(), error) {
	hash, err := torrentx.ParseInfoHash(infoHash)
	if err != nil {
		return nil, err
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("announce %s: port %d is not dialable", infoHash, port)
	}
	ann, err := n.srv.AnnounceTraversal(hash, dht.AnnouncePeer(dht.AnnouncePeerOpts{Port: port}))
	if err != nil {
		return nil, fmt.Errorf("announce %s: %w", infoHash, err)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range ann.Peers {
		}
	}()
	return func() {
		ann.Close()
		<-drained
	}, nil
}

// Peers returns the peer addresses announced for infoHash. It is the M13 half of
// discovery (§9.3): the info-hash comes from the signed snapshot or the item, so
// the lookup reveals nothing an adversary did not already hold.
func (n *Node) Peers(ctx context.Context, infoHash string) ([]string, error) {
	hash, err := torrentx.ParseInfoHash(infoHash)
	if err != nil {
		return nil, err
	}
	ann, err := n.srv.AnnounceTraversal(hash)
	if err != nil {
		return nil, fmt.Errorf("look up peers for %s: %w", infoHash, err)
	}
	defer ann.Close()
	ctx, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	return collectPeers(ctx, ann.Peers), nil
}

// PeersBounded runs the bounded announce traversal for one info-hash: up to
// peerAttempts lookups with peerRetryDelay between them, until peers come back,
// the attempts run out, or the timeout expires. An empty first answer is not an
// answer: a seeder announces asynchronously, so the first get_peers after a
// fresh announce legitimately comes back empty, and "nobody is seeding" may only
// be reported after several traversals have had their chance.
func PeersBounded(ctx context.Context, node *Node, timeout time.Duration, infoHash string) ([]string, error) {
	if node == nil {
		return nil, fmt.Errorf("look up peers for %s: no dht node", infoHash)
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for attempt := 0; ; attempt++ {
		peers, err := node.Peers(ctx, infoHash)
		if err != nil {
			lastErr = err
		} else if len(peers) > 0 || attempt >= peerAttempts {
			return peers, nil
		}
		if time.Now().After(deadline) {
			return nil, lastErr
		}
		if err := sleepCtx(ctx, peerRetryDelay); err != nil {
			return nil, err
		}
	}
}

// collectPeers reads peer values until the traversal stalls or the quiet period
// after the last answer expires.
func collectPeers(ctx context.Context, values <-chan dht.PeersValues) []string {
	seen := make(map[string]struct{})
	quiet := time.NewTimer(peerQuiet)
	defer quiet.Stop()
	for {
		select {
		case pv, ok := <-values:
			if !ok {
				return sortedKeys(seen)
			}
			addPeers(seen, pv.Peers)
			resetTimer(quiet)
		case <-quiet.C:
			return sortedKeys(seen)
		case <-ctx.Done():
			return sortedKeys(seen)
		}
	}
}

// addPeers records every announced peer address.
func addPeers(seen map[string]struct{}, peers []krpc.NodeAddr) {
	for _, peer := range peers {
		seen[net.JoinHostPort(peer.IP.String(), strconv.Itoa(peer.Port))] = struct{}{}
	}
}

// resetTimer restarts a running timer without leaking its tick.
func resetTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(peerQuiet)
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
