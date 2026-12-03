// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish

import (
	"context"
	"os"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/gitops"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
)

// PreparedCandidate is the §12.3 step-5 outcome: a fully signed, staged,
// metainfo-complete candidate whose ref set is frozen. The caller starts a
// durable seed for every metainfo before the commit point, and only a
// committed candidate's Finalize may write publisher state and the pointer.
type PreparedCandidate struct {
	// Snapshot is the signed snapshot document for the frozen ref view.
	Snapshot *snapshot.Snapshot
	// Digest is the signed snapshot's SHA-256 (the pointer's snapshotSha256).
	Digest string
	// SnapshotBytes is the encoded signed snapshot document.
	SnapshotBytes []byte
	// Chunks lists the staged chunk artifacts in plan order.
	Chunks []artifact.Descriptor
	// SnapshotArtifact is the snapshot document's own torrent artifact.
	SnapshotArtifact artifact.Descriptor
	// Metainfos carries chunk and snapshot torrents, ready for a seeder.
	Metainfos [][]byte
}

// PrepareCandidate builds the frozen candidate for one receive-pack push
// (§12.3 step 5) from the proposed ref view. repo must expose the proposed
// refs — a candidate mirror whose object access reaches the quarantine plus
// the live object database — and nothing this function runs may move live
// refs or the pointer. It stages content-addressed data into stateDir, signs
// the next snapshot, and returns the candidate without seeding, recording
// state, or writing the pointer.
func PrepareCandidate(ctx context.Context, opts Options, key *identity.Key, refSet *gitops.RefSet,
	stateDir string, prev *state.Publisher, sequence int64, runner gitops.Ops, repo gitops.Repo,
) (*PreparedCandidate, error) {
	staged, err := stageChunks(ctx, runner, repo, refSet, stateDir, sequence, opts.ChunkBytes, opts.Trackers)
	if err != nil {
		return nil, err
	}
	snap, err := buildSnapshot(opts, key, refSet, prev, sequence, staged.Chunks)
	if err != nil {
		return nil, err
	}
	digest, err := snap.Digest()
	if err != nil {
		return nil, err
	}
	snapshotBytes, err := snap.Encode()
	if err != nil {
		return nil, err
	}
	snapDesc, err := stageSnapshotDoc(stateDir, key.ID(), sequence, snapshotBytes, opts.Trackers)
	if err != nil {
		return nil, err
	}
	metainfos := make([][]byte, 0, len(staged.Chunks)+1)
	for _, desc := range staged.Chunks {
		metainfos = append(metainfos, desc.Metainfo)
	}
	metainfos = append(metainfos, snapDesc.Metainfo)
	return &PreparedCandidate{
		Snapshot:         snap,
		Digest:           digest,
		SnapshotBytes:    snapshotBytes,
		Chunks:           staged.Chunks,
		SnapshotArtifact: snapDesc,
		Metainfos:        metainfos,
	}, nil
}

// FinalizeCandidate is the post-commit publication (§12.3 step 7): the
// candidate is already seeded durably, so this only records the publisher
// state and writes the signed pointer — last — for the exact frozen
// candidate. peers are the seeder addresses the pointer advertises.
func FinalizeCandidate(candidate *PreparedCandidate, key *identity.Key, stateDir string,
	pointerPath string, peers []string,
) error {
	return FinalizeRecorded(key, stateDir, pointerPath, peers, FinalizeInput{
		Sequence:         candidate.Snapshot.Sequence,
		Digest:           candidate.Digest,
		HeadRef:          candidate.Snapshot.Head.Ref,
		HeadOID:          candidate.Snapshot.Head.OID,
		Refs:             candidate.Snapshot.Refs,
		Chunks:           candidate.Chunks,
		SnapshotArtifact: candidate.SnapshotArtifact,
	})
}

// FinalizeInput is everything the post-commit publication needs from one
// frozen candidate. A crash recovery rehydrates it from the transaction
// record instead of re-deriving or re-signing anything (§12.3).
type FinalizeInput struct {
	Sequence         int64
	Digest           string
	HeadRef          string
	HeadOID          string
	Refs             map[string]string
	Chunks           []artifact.Descriptor
	SnapshotArtifact artifact.Descriptor
	// Trackers are announce URL tiers the finalized pointer advertises; they
	// match the announce lists the staged torrents carry. Empty means the
	// pointer stays trackerless.
	Trackers [][]string
}

// FinalizeRecorded records the publisher state for one committed candidate
// and writes the signed pointer last. It re-derives nothing: the digest and
// artifact identities are the prepared candidate's, not a replan.
func FinalizeRecorded(key *identity.Key, stateDir, pointerPath string, peers []string,
	in FinalizeInput,
) error {
	if err := requirePostQuantum(key); err != nil {
		return err
	}
	snap := &snapshot.Snapshot{
		Sequence: in.Sequence,
		Head:     snapshot.Head{Ref: in.HeadRef, OID: in.HeadOID},
		Refs:     in.Refs,
	}
	if err := savePublisherState(stateDir, key, snap, in.Digest, in.Chunks, in.SnapshotArtifact, pointerPath); err != nil {
		return err
	}
	return writePointer(pointerPath, stateDir, key, in.Sequence, in.Digest, in.Chunks, peers, in.Trackers)
}

// stagedBytesPresent reports whether one artifact's data file and metainfo
// still exist with the recorded content length.
func StagedBytesPresent(desc artifact.Descriptor) bool {
	info, err := os.Stat(desc.Path)
	if err != nil || info.Size() != desc.Size {
		return false
	}
	_, err = os.Stat(desc.Path + ".torrent")
	return err == nil
}

// CandidateStagedComplete re-derives nothing: it reports whether a recorded
// candidate's staged artifacts are all present and unchanged on disk, so
// crash reconciliation can finish or refuse a push (§12.3).
func CandidateStagedComplete(candidate *PreparedCandidate) bool {
	for _, desc := range candidate.Chunks {
		if !StagedBytesPresent(desc) {
			return false
		}
	}
	return StagedBytesPresent(candidate.SnapshotArtifact)
}
