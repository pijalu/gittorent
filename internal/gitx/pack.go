// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package gitx

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/pijalu/gittorent/internal/refs"
)

// commitMarker separates the per-commit header from its raw diff lines in
// `git log --format=%x01%H %T --raw` output.
const commitMarker = '\x01'

// PackSettings pins every knob that could make `git pack-objects` produce
// different bytes for the same object set, because a chunk's whole value is that
// two publishers who hold the same objects derive the same torrent from them.
//
// --no-reuse-object/--no-reuse-delta matter most: without them Git copies
// already-compressed data out of the publisher's local packs, so the same object
// would be published as different bytes by a repository that stores it
// differently. The compression settings are pinned through -c overrides because a
// repository-local pack.compression would otherwise leak into published bytes.
var packSettings = []string{
	"-c", "pack.compression=6",
	"-c", "core.compression=6",
	"pack-objects",
	"--stdout",
	"--no-reuse-object",
	"--no-reuse-delta",
	"--window=10",
	"--depth=50",
	"--threads=1",
}

// LoggedCommit is one commit plus the objects its first-parent diff introduced.
type LoggedCommit struct {
	// OID is the commit object id.
	OID string
	// Tree is the commit's root tree.
	Tree string
	// Objects lists the new-side object ids of the raw diff: trees along every
	// changed path (including subdirectories) and changed blobs.
	Objects []string
}

// LogIntroduced walks the commits reachable from revs in parents-before-children
// order and reports, per commit, the objects its diff against its first parent
// introduced.
//
// One canonical-git invocation replaces a `rev-list` per commit, and the
// first-parent diff is what keeps attribution a partition rather than a
// per-parent duplication on merge commits.
func (r *Runner) LogIntroduced(ctx context.Context, repoDir string, revs []string) ([]LoggedCommit, error) {
	if len(revs) == 0 {
		return nil, fmt.Errorf("list commits: no revisions requested")
	}
	args := append([]string{
		"log", "--topo-order", "--reverse", "--root", "--raw", "-r", "-t", "--no-abbrev",
		"--diff-merges=first-parent", "--format=%x01%H %T",
	}, revs...)
	out, err := r.Output(ctx, repoDir, args...)
	if err != nil {
		return nil, fmt.Errorf("list commits and their introduced objects: %w", err)
	}
	return parseLoggedCommits(out)
}

// parseLoggedCommits splits `git log --raw` output into per-commit records.
func parseLoggedCommits(out []byte) ([]LoggedCommit, error) {
	var commits []LoggedCommit
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<22)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		if err := consumeLogLine(&commits, line); err != nil {
			return nil, err
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read git log output: %w", err)
	}
	if len(commits) == 0 {
		return nil, fmt.Errorf("git log reported no commits")
	}
	return commits, nil
}

// consumeLogLine appends one parsed line to commits: a commit header, or one
// raw-diff entry belonging to the commit above it.
func consumeLogLine(commits *[]LoggedCommit, line string) error {
	if line[0] == commitMarker {
		commit, err := parseCommitHeader(strings.TrimPrefix(line, "\x01"))
		if err != nil {
			return err
		}
		*commits = append(*commits, commit)
		return nil
	}
	if line[0] != ':' || len(*commits) == 0 {
		return fmt.Errorf("unexpected git log line %q", line)
	}
	oid, ok := rawDiffNewOID(line)
	if !ok {
		return fmt.Errorf("unexpected raw diff line %q", line)
	}
	if oid != zeroOID {
		last := &(*commits)[len(*commits)-1]
		last.Objects = append(last.Objects, oid)
	}
	return nil
}

// parseCommitHeader parses "<commit oid> <root tree oid>".
func parseCommitHeader(header string) (LoggedCommit, error) {
	fields := strings.Fields(header)
	if len(fields) != 2 || !refs.ValidOID(fields[0]) || !refs.ValidOID(fields[1]) {
		return LoggedCommit{}, fmt.Errorf("unexpected git log header %q", header)
	}
	return LoggedCommit{OID: fields[0], Tree: fields[1]}, nil
}

// zeroOID is the all-zero object id Git prints for a create or delete side.
const zeroOID = "0000000000000000000000000000000000000000"

// rawDiffNewOID extracts the new-side object id from a `--raw` diff line, whose
// shape is ":<oldmode> <newmode> <oldoid> <newoid> <status>\t<path>".
func rawDiffNewOID(line string) (string, bool) {
	meta, _, _ := strings.Cut(line, "\t")
	fields := strings.Fields(meta)
	if len(fields) < 5 {
		return "", false
	}
	return fields[3], true
}

// ReachableObjects lists every object reachable from revs, including annotated
// tag objects, as a set for attribution checks.
func (r *Runner) ReachableObjects(ctx context.Context, repoDir string, revs []string) ([]string, error) {
	if len(revs) == 0 {
		return nil, fmt.Errorf("list objects: no revisions requested")
	}
	args := append([]string{"rev-list", "--objects", "--no-object-names"}, revs...)
	out, err := r.Output(ctx, repoDir, args...)
	if err != nil {
		return nil, fmt.Errorf("list reachable objects: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	ids := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		if !refs.ValidOID(line) {
			return nil, fmt.Errorf("unexpected object id %q", line)
		}
		ids = append(ids, line)
	}
	return ids, nil
}

// ObjectSizes maps every requested object id to its uncompressed size, using one
// `git cat-file --batch-check` invocation.
func (r *Runner) ObjectSizes(ctx context.Context, repoDir string, ids []string) (map[string]int64, error) {
	sizes := make(map[string]int64, len(ids))
	if len(ids) == 0 {
		return sizes, nil
	}
	cmd := exec.CommandContext(ctx, r.Git, "cat-file", "--batch-check=%(objectname) %(objectsize)")
	cmd.Dir = repoDir
	cmd.Env = Env()
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("read object sizes: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseObjectSizes(stdout.String())
}

// parseObjectSizes parses `%(objectname) %(objectsize)` lines, rejecting the
// "missing" and "ambiguous" markers Git prints instead of a size.
func parseObjectSizes(out string) (map[string]int64, error) {
	sizes := make(map[string]int64)
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !refs.ValidOID(fields[0]) {
			return nil, fmt.Errorf("unexpected cat-file output %q", line)
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("unexpected object size in %q: %w", line, err)
		}
		sizes[fields[0]] = size
	}
	return sizes, nil
}

// PackObjects writes a self-contained pack of exactly ids to out. The pack
// format is deterministic for a given object set: identical ids in identical
// order produce identical bytes, which is what makes published chunks
// content-addressed.
func (r *Runner) PackObjects(ctx context.Context, repoDir string, out io.Writer, ids []string) error {
	if len(ids) == 0 {
		return fmt.Errorf("pack objects: empty object list")
	}
	for _, id := range ids {
		if !refs.ValidOID(id) {
			return fmt.Errorf("pack objects: invalid object id %q", id)
		}
	}
	args := append(append([]string{}, packSettings...), "--delta-base-offset")
	cmd := exec.CommandContext(ctx, r.Git, args...)
	cmd.Dir = repoDir
	cmd.Env = Env()
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	cmd.Stdout = out
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pack %d objects: %v: %s", len(ids), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// IndexPack installs one self-contained pack file into repoDir's object
// database. A thin pack is rejected: published chunks never reference objects
// that live outside themselves.
func (r *Runner) IndexPack(ctx context.Context, repoDir, packPath string) error {
	file, err := os.Open(packPath)
	if err != nil {
		return fmt.Errorf("open chunk %s: %w", packPath, err)
	}
	defer func() { _ = file.Close() }()
	cmd := exec.CommandContext(ctx, r.Git, "index-pack", "--stdin")
	cmd.Dir = repoDir
	cmd.Env = Env()
	cmd.Stdin = file
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("index chunk %s: %v: %s", packPath, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
