// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/pijalu/gittorent/internal/artifact"
	"github.com/pijalu/gittorent/internal/fsx"
	"github.com/pijalu/gittorent/internal/gitx"
	"github.com/pijalu/gittorent/internal/identity"
	"github.com/pijalu/gittorent/internal/magnet"
	"github.com/pijalu/gittorent/internal/snapshot"
	"github.com/pijalu/gittorent/internal/state"
)

// stageBundle exports the published refs into a bundle, verifies it, and stages
// it as an immutable artifact.
func stageBundle(ctx context.Context, repo *gitx.Repo, refSet *gitx.RefSet, stateDir string,
	sequence int64,
) (artifact.Descriptor, error) {
	exportDir := filepath.Join(stateDir, "export", strconv.FormatInt(sequence, 10))
	if err := os.MkdirAll(exportDir, 0o700); err != nil {
		return artifact.Descriptor{}, fmt.Errorf("create export directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(exportDir) }()

	name := fmt.Sprintf("got-%d.bundle", sequence)
	bundlePath := filepath.Join(exportDir, name)
	revs := sortedRefNames(refSet.Refs)
	if err := repo.CreateBundle(ctx, bundlePath, revs, nil); err != nil {
		return artifact.Descriptor{}, err
	}
	if err := repo.Runner.VerifyBundle(ctx, repo.GitDir, bundlePath); err != nil {
		return artifact.Descriptor{}, err
	}
	return ingestIntoStaging(stateDir, sequence, bundlePath, name)
}

// writeSnapshot stores the signed snapshot document next to the publisher state
// and returns its path relative to stateDir.
func writeSnapshot(stateDir string, sequence int64, data []byte) (string, error) {
	rel := filepath.Join("snapshots", strconv.FormatInt(sequence, 10)+".json")
	if err := fsx.WriteFileAtomic(filepath.Join(stateDir, rel), data, 0o600); err != nil {
		return "", fmt.Errorf("write snapshot: %w", err)
	}
	return rel, nil
}

// stageSnapshot publishes the stored snapshot document as its own single-file
// torrent (plan.md §3.2c), so its info-hash becomes the magnet's locator.
func stageSnapshot(stateDir, snapshotRel, repository string, sequence int64) (artifact.Descriptor, error) {
	name := magnet.SnapshotName(repository, sequence)
	return ingestIntoStaging(stateDir, sequence, filepath.Join(stateDir, snapshotRel), name)
}

// ingestIntoStaging copies src into the sequence's staging directory under name,
// hashes it, builds its v1 metainfo, and writes the metainfo next to it so a
// restarted publisher can re-seed without re-deriving anything.
func ingestIntoStaging(stateDir string, sequence int64, src, name string) (artifact.Descriptor, error) {
	staging, err := artifact.NewDir(filepath.Join(stateDir, "staging", strconv.FormatInt(sequence, 10)))
	if err != nil {
		return artifact.Descriptor{}, err
	}
	desc, err := staging.Ingest(src, name)
	if err != nil {
		return artifact.Descriptor{}, err
	}
	if err := fsx.WriteFileAtomic(desc.Path+".torrent", desc.Metainfo, 0o600); err != nil {
		return artifact.Descriptor{}, fmt.Errorf("write metainfo: %w", err)
	}
	return desc, nil
}

// snapshotTorrentRel is the state-relative path of a snapshot torrent's metainfo.
func snapshotTorrentRel(sequence int64, name string) string {
	return filepath.Join("staging", strconv.FormatInt(sequence, 10), name+".torrent")
}

// stagingDir is the state-relative staging directory of one publication.
func stagingDir(sequence int64) string {
	return filepath.Join("staging", strconv.FormatInt(sequence, 10))
}

// loadPublishedArtifact rebuilds the artifact descriptor for a recorded
// publication from the metainfo stored next to it.
func loadPublishedArtifact(stateDir string, record *state.Publisher) (artifact.Descriptor, []byte, *snapshot.Snapshot, error) {
	if len(record.Artifacts) != 1 {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("publisher state lists %d artifacts, this build serves exactly 1",
			len(record.Artifacts))
	}
	rec := record.Artifacts[0]
	miPath := filepath.Join(stateDir, rec.Torrent)
	miBytes, err := os.ReadFile(miPath)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("read stored metainfo %s: %w", miPath, err)
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, err
	}
	if info.InfoHash != rec.InfoHash || info.Length != rec.Size {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("stored metainfo for %s does not match the publisher record", rec.InfoHash)
	}
	snapshotBytes, err := os.ReadFile(filepath.Join(stateDir, record.Snapshot))
	if err != nil {
		return artifact.Descriptor{}, nil, nil, fmt.Errorf("read stored snapshot: %w", err)
	}
	snap, err := snapshot.Decode(snapshotBytes)
	if err != nil {
		return artifact.Descriptor{}, nil, nil, err
	}
	desc := artifact.Descriptor{
		Name:     rec.Name,
		Path:     filepath.Join(stateDir, stagingDir(record.Sequence), rec.Name),
		SHA256:   rec.SHA256,
		Size:     rec.Size,
		InfoHash: rec.InfoHash,
		Metainfo: miBytes,
	}
	return desc, snapshotBytes, snap, nil
}

// loadSnapshotTorrent reads the snapshot torrent's stored metainfo.
func loadSnapshotTorrent(stateDir string, record *state.Publisher) ([]byte, error) {
	if record.SnapshotTorrent == "" || record.SnapshotInfoHash == "" {
		return nil, fmt.Errorf("publication %d predates magnet links; run `got publish` to publish a shareable link",
			record.Sequence)
	}
	miBytes, err := os.ReadFile(filepath.Join(stateDir, record.SnapshotTorrent))
	if err != nil {
		return nil, fmt.Errorf("read stored snapshot metainfo: %w", err)
	}
	info, err := artifact.Parse(miBytes)
	if err != nil {
		return nil, err
	}
	if info.InfoHash != record.SnapshotInfoHash {
		return nil, fmt.Errorf("stored snapshot metainfo is %s, publisher record says %s",
			info.InfoHash, record.SnapshotInfoHash)
	}
	return miBytes, nil
}

// buildSnapshot assembles and signs the snapshot record for this publication.
func buildSnapshot(opts Options, key *identity.Key, refs *gitx.RefSet, prev *state.Publisher,
	sequence int64, desc artifact.Descriptor,
) (*snapshot.Snapshot, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	snap := &snapshot.Snapshot{
		Format:       snapshot.Format,
		Repository:   key.ID(),
		Sequence:     sequence,
		ObjectFormat: snapshot.ObjectFormatSHA1,
		Head:         snapshot.Head{Ref: refs.Head, OID: refs.OID},
		Refs:         refs.Refs,
		Artifacts: []snapshot.Artifact{{
			Kind:          snapshot.KindGitBundle,
			Role:          snapshot.RoleBase,
			InfoHash:      desc.InfoHash,
			SHA256:        desc.SHA256,
			Size:          desc.Size,
			CreationToken: sequence,
		}},
		PublishedAt: now().UTC().Truncate(time.Second).Format(time.RFC3339),
		Extensions:  map[string]json.RawMessage{},
	}
	if prev != nil && prev.SnapshotDigest != "" {
		previous := prev.SnapshotDigest
		snap.Previous = &previous
	}
	if err := snap.Sign(key); err != nil {
		return nil, err
	}
	if err := snap.ValidateFor(key.Public()); err != nil {
		return nil, fmt.Errorf("self-check of the signed snapshot failed: %w", err)
	}
	return snap, nil
}

// savePublisherState records the publication, including the snapshot torrent so
// `got serve` can re-advertise the same magnet link after a restart.
func savePublisherState(stateDir string, key *identity.Key, snap *snapshot.Snapshot,
	digest, snapshotRel string, desc, snapDesc artifact.Descriptor,
) error {
	record := &state.Publisher{
		Repository:       key.ID(),
		Sequence:         snap.Sequence,
		SnapshotDigest:   digest,
		Snapshot:         snapshotRel,
		SnapshotName:     snapDesc.Name,
		SnapshotInfoHash: snapDesc.InfoHash,
		SnapshotTorrent:  snapshotTorrentRel(snap.Sequence, snapDesc.Name),
		HeadRef:          snap.Head.Ref,
		HeadOID:          snap.Head.OID,
		Refs:             snap.Refs,
		Artifacts: []state.ArtifactRecord{{
			InfoHash: desc.InfoHash,
			SHA256:   desc.SHA256,
			Size:     desc.Size,
			Role:     snapshot.RoleBase,
			Name:     desc.Name,
			Torrent:  filepath.Join(stagingDir(snap.Sequence), desc.Name+".torrent"),
		}},
	}
	if err := record.Save(stateDir); err != nil {
		return err
	}
	return nil
}
