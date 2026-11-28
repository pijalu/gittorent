// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package dhtx

import (
	"context"
	"fmt"
	"time"

	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/dht/v2/exts/getput"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/traversal"
	"github.com/anacrolix/log"

	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/logx"
)

// This file is the publishing half of the node: signing and putting the mutable
// item that makes a repository name resolvable, plus the small amount of patience
// a cold routing table requires. Reading items lives in node.go, because a lookup
// has to collect several answers to detect equivocation while a put has exactly
// one thing to accomplish.

// maxBootstrapAttempts bounds the retries spent waiting for a cold node to learn a
// peer. Each attempt is a full traversal, which is what triggers the bootstrap, so
// a handful of them covers a slow start without turning a network with nothing on
// it into a long hang.
const maxBootstrapAttempts = 4

// retryDelay separates two attempts at an operation the routing table was not yet
// ready for: long enough for a bootstrap exchange to complete, short enough to be
// invisible in a healthy run.
const retryDelay = 100 * time.Millisecond

// quietLogger drops the library's warnings. Republication is idempotent, so a
// refresh that finds this sequence already stored, or one node out of many that went
// away, is reported as a warning about that node — noise in a publisher's terminal,
// and never the reason an operation succeeded or failed. Errors still print.
func quietLogger() log.Logger { return logx.Logger() }

// Put publishes it at the repository's rendezvous target. Republication is
// idempotent: the same sequence with the same value is accepted, a lower sequence
// is refused, and the sequence in the item is the sequence on the wire.
//
// A node bootstraps lazily, inside the traversal a put performs, so the first put
// after New can reach nobody even on a machine with working connectivity: it is
// retried while the caller's context allows before "no dht node reachable" is
// reported. A node configured without any bootstrap source has nobody to learn
// from and fails on the first attempt.
func (n *Node) Put(ctx context.Context, key *identity.Key, it Item) error {
	value, err := EncodeItem(it)
	if err != nil {
		return err
	}
	signature := SignItem(key, it.Sequence, value)
	// The traversals below read their logger from the context, so this is where the
	// library's per-node warnings are filtered out.
	ctx = log.ContextWithLogger(ctx, quietLogger())
	for attempt := 0; ; attempt++ {
		var putErr error
		stats, err := n.putOnce(ctx, key.Public(), it, value, signature, &putErr)
		if putErr != nil {
			return putErr
		}
		if err != nil {
			return fmt.Errorf("publish dht item for %s: %w", key.ID(), err)
		}
		if stats != nil && stats.NumResponses > 0 {
			return nil
		}
		if !n.retry(ctx, attempt) {
			return fmt.Errorf("%w: no dht node answered a put for %s; configure GOT_DHT_BOOTSTRAP",
				ErrNoNode, key.ID())
		}
	}
}

// putOnce performs one put attempt and hands back the rollback refusal, if the
// target already holds a higher sequence.
func (n *Node) putOnce(ctx context.Context, pub []byte, it Item, value, signature []byte,
	putErr *error,
) (*traversal.Stats, error) {
	var key32 [32]byte
	copy(key32[:], pub)
	return getput.Put(ctx, krpc.ID(Target(pub)), n.srv, []byte(Salt), func(autoSeq int64) bep44.Put {
		if autoSeq > it.Sequence {
			*putErr = fmt.Errorf("%w: the dht already holds sequence %d, refusing to publish %d",
				ErrRollback, autoSeq, it.Sequence)
			return bep44.Put{}
		}
		put := bep44.Put{
			V:    value,
			K:    &key32,
			Salt: []byte(Salt),
			Seq:  it.Sequence,
			Cas:  autoSeq,
		}
		copy(put.Sig[:], signature)
		return put
	})
}

// retry pauses between attempts and reports whether another one is worthwhile: the
// caller still has time, and this node has somewhere to learn peers from.
func (n *Node) retry(ctx context.Context, attempt int) bool {
	if !n.bootstrap || attempt >= maxBootstrapAttempts {
		return false
	}
	timer := time.NewTimer(retryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
