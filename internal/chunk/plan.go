// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

// Package chunk turns a repository's published history into content-addressed
// chunks: self-contained Git packs whose boundaries depend on the objects they
// hold, not on the repository that published them.
//
// That is the whole point of the package. A full-bundle publication re-publishes
// every byte of a repository on each publish, so a fork with three extra commits
// shares nothing with its upstream. A chunked publication reuses everything
// except the chunks that actually contain new objects, because two repositories
// that hold the same objects derive the same pack bytes and therefore the same
// torrent info-hashes.
//
// Git owns all object and pack semantics: chunk boundaries are decided over what
// `git log --raw` says each commit introduced, and chunk bytes come from
// `git pack-objects` with every source of local variation pinned (see
// gitops.Ops.PackObjects).
package chunk

import (
	"fmt"
	"sort"

	"github.com/pijalu/gittorent/internal/gitops"
)

// Planning defaults.
//
// The number that matters to a user is not the chunk count, it is what an *update*
// costs: publishing a commit re-sends every chunk whose object list changed. With one
// large chunk, a small repository pays for its whole self on every publication — measured
// at 132 KB growing to 4.3 MB over five publications of a five-commit fixture. A target of
// half a megabyte bounds that cost at roughly one chunk, at the price of more torrents:
// half a megabyte per torrent is the trade this default makes, and --chunk-bytes moves it.
const (
	// DefaultTargetBytes is the chunk size to aim for.
	DefaultTargetBytes int64 = 512 << 10
	// DefaultMinBytes is the size after which a commit boundary may end a chunk.
	DefaultMinBytes int64 = DefaultTargetBytes
	// DefaultMaxBytes is the safety valve that ends a chunk regardless.
	DefaultMaxBytes int64 = 8 * DefaultTargetBytes
	// DefaultBoundaryRange is how many leading object-id values count as a boundary: one
	// commit in DefaultBoundaryRange ends a chunk. The maximum, 16, makes every commit a
	// boundary, which is what keeps a chunk near the target instead of a multiple of it.
	DefaultBoundaryRange = 16
	// maxBoundaryRange is the number of distinct leading hex digits.
	maxBoundaryRange = 16
)

// Options tunes chunk planning. Zero values select the defaults.
type Options struct {
	// TargetBytes is the chunk size to aim for: it sets MinBytes and, at eight times its
	// value, the MaxBytes safety valve. It is the one knob a user needs, and the publish
	// commands expose it as --chunk-bytes.
	TargetBytes int64
	// MinBytes is the size after which a commit boundary may end a chunk.
	MinBytes int64
	// MaxBytes ends a chunk unconditionally once it is reached.
	MaxBytes int64
	// BoundaryRange is one commit in how many ends a chunk, capped at 16 (every
	// commit). Larger values mean fewer, larger chunks.
	BoundaryRange int
}

// withDefaults returns a copy with every unset bound replaced.
func (o Options) withDefaults() Options {
	if o.TargetBytes > 0 {
		// An explicit target wins over the individual bounds: one number to reason about.
		o.MinBytes = o.TargetBytes
		o.MaxBytes = 8 * o.TargetBytes
		o.BoundaryRange = maxBoundaryRange
	}
	if o.MinBytes <= 0 {
		o.MinBytes = DefaultMinBytes
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxBytes < o.MinBytes {
		o.MaxBytes = o.MinBytes
	}
	switch {
	case o.BoundaryRange <= 0:
		o.BoundaryRange = DefaultBoundaryRange
	case o.BoundaryRange > maxBoundaryRange:
		o.BoundaryRange = maxBoundaryRange
	}
	return o
}

// Chunk is one planned pack: a set of object ids and the uncompressed bytes they
// occupy.
type Chunk struct {
	// Objects are the object ids the chunk pack must contain, sorted.
	Objects []string
	// Bytes is the total uncompressed size of Objects.
	Bytes int64
}

// PlanOfObjects groups the objects of one repository into chunks whose boundaries
// depend only on the objects themselves.
//
// Attribution is what makes the boundary content-defined: each object belongs to
// the first commit, in parents-before-children order, that introduced it. A fork
// that appends commits therefore leaves every earlier chunk untouched instead of
// shifting every boundary after the edit, which is exactly what a byte-offset
// split would do.
func PlanOfObjects(commits []gitops.LoggedCommit, published []string, sizes map[string]int64, opts Options) ([]Chunk, error) {
	opts = opts.withDefaults()
	if len(commits) == 0 {
		return nil, fmt.Errorf("plan chunks: no commits to publish")
	}
	reachable := make(map[string]struct{}, len(published))
	for _, id := range published {
		reachable[id] = struct{}{}
	}
	attributed := make(map[string]struct{}, len(published))
	builder := &planner{sizes: sizes, attributed: attributed, reachable: reachable, opts: opts}
	for _, commit := range commits {
		introduced, err := builder.introducedBy(commit)
		if err != nil {
			return nil, err
		}
		builder.cur.Objects = append(builder.cur.Objects, introduced...)
		builder.cur.Bytes += builder.sizeOf(introduced)
		if builder.close(commit.OID) {
			return nil, builder.err
		}
	}
	builder.flush()
	if err := builder.addRemainder(published); err != nil {
		return nil, err
	}
	if len(builder.chunks) == 0 {
		return nil, fmt.Errorf("plan chunks: the published refs contain no objects")
	}
	return builder.chunks, nil
}

// planner accumulates chunks while walking commits.
type planner struct {
	chunks     []Chunk
	cur        Chunk
	sizes      map[string]int64
	attributed map[string]struct{}
	reachable  map[string]struct{}
	opts       Options
	err        error
}

// introducedBy returns the objects this commit contributes: the commit itself,
// its root tree, and every new-side object of its first-parent diff that no
// earlier commit in the walk already contributed.
func (p *planner) introducedBy(commit gitops.LoggedCommit) ([]string, error) {
	candidates := make([]string, 0, len(commit.Objects)+2)
	candidates = append(candidates, commit.OID, commit.Tree)
	candidates = append(candidates, commit.Objects...)
	introduced := make([]string, 0, len(candidates))
	for _, id := range candidates {
		if _, ok := p.reachable[id]; !ok {
			return nil, fmt.Errorf("plan chunks: commit %s names object %s, which is not reachable from the published refs", commit.OID, id)
		}
		if _, done := p.attributed[id]; done {
			continue
		}
		if _, ok := p.sizes[id]; !ok {
			return nil, fmt.Errorf("plan chunks: no size recorded for object %s", id)
		}
		p.attributed[id] = struct{}{}
		introduced = append(introduced, id)
	}
	return introduced, nil
}

// close ends the current chunk when it is big enough and the commit is a
// content-defined boundary, or when it hits the hard cap. It reports a fatal
// planning error, not a closure.
func (p *planner) close(commitOID string) bool {
	switch {
	case p.cur.Bytes >= p.opts.MaxBytes:
		p.flush()
	case p.cur.Bytes >= p.opts.MinBytes && isBoundary(commitOID, p.opts.BoundaryRange):
		p.flush()
	}
	return p.err != nil
}

// flush closes the current chunk if it holds anything.
func (p *planner) flush() {
	if len(p.cur.Objects) == 0 {
		return
	}
	sort.Strings(p.cur.Objects)
	p.chunks = append(p.chunks, p.cur)
	p.cur = Chunk{}
}

// addRemainder emits the objects nothing attributed to a commit — annotated tag
// objects, and any tree Git did not report as changed — as one final chunk, so a
// publication always covers every object its refs reach.
func (p *planner) addRemainder(published []string) error {
	rest := make([]string, 0, len(published))
	for _, id := range published {
		if _, done := p.attributed[id]; done {
			continue
		}
		if _, ok := p.sizes[id]; !ok {
			return fmt.Errorf("plan chunks: no size recorded for object %s", id)
		}
		p.attributed[id] = struct{}{}
		rest = append(rest, id)
	}
	if len(rest) == 0 {
		return nil
	}
	sort.Strings(rest)
	p.chunks = append(p.chunks, Chunk{Objects: rest, Bytes: p.sizeOf(rest)})
	return nil
}

// sizeOf sums the uncompressed size of the given objects.
func (p *planner) sizeOf(ids []string) int64 {
	var total int64
	for _, id := range ids {
		total += p.sizes[id]
	}
	return total
}

// isBoundary reports whether a commit object id ends a chunk. Only the leading
// hex digit is consulted, so the decision depends on the commit alone and not on
// how many commits precede it — which is what keeps a fork's earlier chunks
// identical to its upstream's.
func isBoundary(commitOID string, boundaryRange int) bool {
	if commitOID == "" {
		return false
	}
	digit := commitOID[0]
	var value byte
	switch {
	case digit >= '0' && digit <= '9':
		value = digit - '0'
	case digit >= 'a' && digit <= 'f':
		value = digit - 'a' + 10
	default:
		return false
	}
	return int(value) < boundaryRange
}

// TotalBytes reports the packed object bytes a plan covers.
func TotalBytes(chunks []Chunk) int64 {
	var total int64
	for _, c := range chunks {
		total += c.Bytes
	}
	return total
}
