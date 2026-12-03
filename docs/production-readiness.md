# Production readiness: what is missing, and why

`got` does what it claims in the small: publish, verify, clone, update, over a real network. This page
is the other half — the list of things that would bite a user who relies on it for work, each one
observed rather than imagined, each one tracked as an issue and ranked by what breaks first.

Read it as an audit, not a roadmap. An item leaves this page when its acceptance test exists and the
issue is closed.

## How this was reviewed

Two days of driving the tool the way a user would, on this repository, with the publisher and the
consumer on separate network stacks:

- `make e2e-network` — publish here, clone from a Linux container over the LAN (see
  [`platforms.md`](platforms.md));
- five sequential publications of a fixture repository, measuring the consumer cache after each
  (`GOT_CACHE` fresh), to see what an update really costs;
- one-line publication against this repository, to see incremental chunking at realistic size;
- `lsof` on a running seeder, to see which sockets it opens and keeps;
- a clone from a pointer file followed by pulls, to see whether a pointer clone can move forward.

Where a claim needed code instead of a run, the file and function are named. Nothing here is a
guess about intent; each finding states the command, the output, and the consequence.

## Findings, worst first

| # | Finding | Blast radius | Issue | Status |
| --- | --- | --- | --- | --- |
| 1 | A clone from a **pointer file** can never be updated: `origin` is the pointer path, and a pointer pins one publication | A shared pointer is a dead end for updates — one of the five locators had no update path | [#8](https://github.com/pijalu/gittorent/issues/8) | **fixed** |
| 2 | The **cache is never pruned**: every verified sequence's snapshot and chunk packs stay forever | Subscribers' disks grow with publication count, not repository size (132 KB → 4.3 MB in four pulls) | [#9](https://github.com/pijalu/gittorent/issues/9) | **fixed** |
| 3 | A **successful clone prints library warnings** to stderr | Users cannot tell noise from failure; every clone of a healthy publication looks broken | [#13](https://github.com/pijalu/gittorent/issues/13) | **fixed** |
| 4 | A seeder cannot **cap upload, download or peer count** | The tool cannot be left running on a shared or metered connection | [#10](https://github.com/pijalu/gittorent/issues/10) | **fixed** |
| 5 | Small repositories **re-transfer in full** on every publication; chunk sizing is not configurable | Every update costs the whole repository for projects under one chunk | [#11](https://github.com/pijalu/gittorent/issues/11) | **fixed** |
| 6 | A seeder **dials its own public address**, keeping dead sockets in `SYN_SENT` | Wasted sockets and retries, noisy logs, slower peer discovery | [#12](https://github.com/pijalu/gittorent/issues/12) | **fixed** |
| 7 | A consumer arriving at a **seeder that is at its peer cap waits forever** instead of queueing | A capped seeder turns "busy" into "unreachable" for everyone who arrives later | [#17](https://github.com/pijalu/gittorent/issues/17) | **fixed** |
| 8 | `got cache prune` does not **coordinate with a running daemon**: the engine holds no cache lock and the wired `PruneCacheLocal` has no CLI caller | Prune deletes packs the daemon is serving; its statistics keep counting them and consumers starve — or, on Windows, prune fails outright | [#38](https://github.com/pijalu/gittorent/issues/38) | **open** |

## 1. A pointer clone cannot move forward

**Fixed.** A pointer names its repository in its own document, so `got clone --pointer` now records
`got::follow:/path/pointer.json`: `internal/pointer.ReadFile` lets `source.RepositoryOf` and
`source.PeersOf` answer for a pointer, and `source.Follow` treats it like any other pin — newest
publication first, pointer as the fallback. `TestE2EPullFromAPointerOriginFollowsToo` publishes
twice and asserts the pull lands `two.txt`; `TestFollowWrapsAPointerFile` covers the wiring, and an
offline pull stays silent (a deliberate `GOT_DHT=off` is not a failure to warn about).

The original reproduction, kept for the record:

```
$ got clone --pointer /tmp/g/p1.json /tmp/g/clone
$ git -C /tmp/g/clone remote -v
origin	got::/tmp/g/p1.json (fetch)
$ got pull --repo /tmp/g/clone          # the publisher is at sequence 5
Already up to date.
```

Magnet and packed clones record `got::follow:<pin>` and resolve the newest publication by repository
ID. A pointer carries the same ID, but `source.RepositoryOf` returns "" for a path, so
`followOrigin` leaves the origin alone and `got pull` re-reads the same stale file.

**What a user experiences:** "I shared a pointer, someone cloned it, and they never receive my
updates." The fix is small: read the pointer once at clone time and record `got::follow:<path>`, with
the pointer as the fallback when discovery is unavailable — the same shape magnet and packed links
already use.

## 2. The cache only grows

**Fixed.** `got cache info` reports the root, the repositories, their highest verified sequence and
the bytes by category; `got cache prune [--keep N] [--dry-run]` keeps the newest N snapshots, every
snapshot at or above the sequence the state record names, and every chunk pack a retained snapshot
references — and drops the rest, with each dropped pack's torrent document. Three things
are never touched: the state record that enforces sequence monotonicity, the mirror of the newest
verified snapshot, and the torrent database. On the cache measured below, `--keep 2` removed 6 files
and 1.2 MB while the clone still pulled offline and the guard still refused the older sequence.
`TestE2ECachePruneBoundsARealCache` covers the command end to end, and
`internal/cache.TestPruneKeepsTheRollbackGuard` covers the safety property directly.

Measured, consumer cache, five publications of a five-commit fixture:

| step | cache | files |
| --- | --- | --- |
| after clone (sequence 1) | 132 KB | 28 |
| after pull to sequence 2 | 732 KB | 31 |
| after pull to sequence 3 | 1624 KB | 34 |
| after pull to sequence 4 | 2816 KB | 37 |
| after pull to sequence 5 | 4296 KB | 40 |

`cache/chunks/` holds one pack per sequence (305 KB, 606 KB, 906 KB, 1206 KB — cumulative), plus
`cache/repos/<id>/snapshots/{1…5}.json`. The only deletions in the codebase are scratch directories in
`internal/fetch/fetch.go` and pack build temp files in `internal/chunk/artifact.go`. Nothing removes a
superseded pack, and nothing offers to.

The rollback guard needs *the highest sequence* to survive, not every snapshot: `--keep N` can drop
older snapshots and the packs only they reference without weakening it.

## 3. Successful commands print library noise

**Fixed.** `internal/logx` is now the one place that decides: libraries report at Error by
default, and `GOT_DEBUG=1` hands them the process logger back. Every client and server config
takes its logger from there (`torrentx.LoopbackConfig`, `torrentx.PublicConfig`, the DHT node,
the UPnP probe). `TestE2ECloneIsQuietOnSuccess` clones a publication and fails if any library
line appears on an exit-0 run; the switch itself is covered by
`internal/logx.TestDebugSwitchRestoresLibraryLogging`.

Seven `WRN … msg="error closing storage: setting piece completion batch: database not open"` lines,
one per torrent, on a clone that exits 0. `internal/torrentx` quiets the logger only for UPnP
discovery; `internal/dhtx` only for its own server. Everything else inherits the library default.

The consequence is not cosmetic: a user who sees warnings on every clone learns to ignore stderr,
which is where real failures appear.

## 4. No resource limits on a seeder

**Fixed.** `--max-upload`, `--max-download` and `--max-peers` exist on `publish`, `serve` and
`seed`, and the same caps can be set once for a service through `GOT_MAX_UPLOAD`,
`GOT_MAX_DOWNLOAD` and `GOT_MAX_PEERS`. Absent means unlimited, so nothing about a laptop seeder
changed. `torrentx.Limits` installs a `rate.Limiter` per direction and the per-torrent connection
cap; the header prints `limits upload 500k/s, peers 20/torrent` so an operator can see what took
effect. Measured on a real loopback transfer: 512 KB at a 128k/s cap took 3.94 s, the same transfer
uncapped took 6 ms.

`got publish --help` has `--repo`, `--pointer`, `--listen`, `--torrent`, `--bootstrap`, `--peer`,
`--no-announce`, `--offline`. Nothing bounds upload, download, or connections
(`internal/torrentx.PublicConfig` never sets `UploadRateLimiter`, `DownloadRateLimiter`, or a peer
cap). Publishing this repository made the client seed at line rate for as long as it ran.

## 5. Small repositories pay full price per publication

**Fixed.** Chunk planning now aims at a target: `--chunk-bytes` / `GOT_CHUNK_BYTES`, default 512 KB,
which replaces the pair of bounds nobody could reach (MinBytes 1 MB with one commit in four as a
boundary, so a small history was always a single chunk). On the fixture that produced the finding,
five 300 KB commits:

| target | chunks | update rebuilds |
| --- | --- | --- |
| 4 MB | 1 | 1 of 1 (the whole repository) |
| 512 KB (default) | 3 | 1 of 3 |
| 64 KB | 5 | 1 of 5 |

This repository plans 13 chunks at the default, and a one-line commit rebuilds one of them.
`TestE2EChunkBytesBoundsWhatAnUpdateCosts` asserts the update rebuilds fewer chunks than exist, and
`TestE2EChunkBytesFlagIsHonoured` asserts the flag splits further. The cost is more torrents (and one
announcement each), stated in docs/concepts.md.

```
sequence 1  chunks 1 (new 1, already staged 0)
sequence 2  chunks 1 (new 1, already staged 0)
… same for sequences 3, 4, 5
```

This repository does better — `chunks 6 (new 1, already staged 5)` after a one-line change — because
it is big enough to be split. `internal/publish/stage.go` passes `chunk.Options{}`, so the policy is
`MinBytes` 1 MB, `MaxBytes` 64 MB, `BoundaryRange` 4, and a small history hits no boundary: one chunk
holds everything, so any commit rewrites it and every consumer downloads it again.

Chunk-level dedupe is sound. What is missing is a way to bound the size of a chunk, and defaults
chosen with the cost of *updates* in mind rather than only the overhead of torrents.

## 6. A seeder dials itself

**Fixed.** Two causes, both closed. The torrent client was running its own DHT as well as
`internal/dhtx`, so it rediscovered this node's announced address and dialled it —
`PublicConfig` now sets `NoDHT`, leaving one discovery owner (PEX stays on, because swapping
connected peers is how a swarm spreads addresses nobody had to look up). And the addresses we
do dial pass through `swarm.FilterSelf`, which drops this node's own announced and listen
addresses before any hint, DHT answer or PEX message reaches the client.

Measured on a publication that used to open seven `SYN_SENT` sockets to its own boundary
address: zero outbound connections, and the listener still on every interface.

```
got 23118 TCP 192.168.0.137:59764->81.164.148.85:59470 (SYN_SENT)
… seven sockets, all to this host's own boundary address and its own past listen ports …
```

`81.164.148.85` is the UPnP-reported external address of this host, and `59434/59541/59761` are the
ports of its own earlier publications. The peer list contains this node, so the client tries to dial
itself, and home routers do not hairpin.

## 7. A capped seeder locked consumers out

**Fixed.** The peer cap added for #10 protects the machine but had a consequence nobody had
tested: a consumer that arrives while the seeder is full connects, is dropped, and never tries
again. With three peers allowed per torrent and four consumers, one clone waited until its
context expired — and a `got clone` with no timeout waits forever:

```
$ go test -tags e2e ./internal/e2e -run TestE2ESwarmServesManyLeechersAtOnce
    seeders [192.168.0.137:59651], cap 3/torrent, 4 consumers
panic: test timed out after 2m0s
```

With the cap raised to 8 the same four consumers verified in 855 ms, which is what identified
saturation rather than concurrency as the cause. `internal/torrentx` now re-offers the hint peers
whenever a transfer is incomplete with no active peer (`reofferWhileStarved`), so a consumer queues
behind a full seeder instead of giving up. The same test at the original cap now finishes:

```
    swarm_test.go:71: 24 consumers verified in 1.737s
    swarm_test.go:78: seeder 0 uploaded 1788799 bytes
    swarm_test.go:78: seeder 1 uploaded 4270631 bytes
    swarm_test.go:78: seeder 2 uploaded 3597906 bytes
    swarm_test.go:86: peak concurrent peers per torrent stayed within 3
```

Three seeders, two dozen consumers, one host: every clone verified its refs, every seeder
contributed bytes rather than one machine serving everyone, and no torrent ever held more than
the configured three connections. That is the concurrency half of scale, and it is now asserted
rather than assumed. The network half — peers behind different NATs, thousands of consumers — is
not reproducible on one host and is stated as a limitation in [`platforms.md`](platforms.md).

## 8. Pruning a cache the daemon is seeding

**Open** — [#38](https://github.com/pijalu/gittorent/issues/38). The daemon and the prune command
were each built to be safe, and they are not safe together yet. `got cache prune` takes the
cache's exclusive lock — the same lock that makes it wait for `got serve`, `got seed`, clones and
fetches — but the daemon's transfer engine (`internal/transfer`) mounts cache roots without
`fetch.LockCache`, so the lock does not exclude it. The coordination prune needs already exists
inside the daemon: `internal/daemon/prune.go` quiesces the engine's roots, prunes under the
exclusive lock, rescans and resumes, and `PruneCacheLocal` exposes it over RPC — but no CLI path
calls it; `cmd/got/cache.go` runs `cache.Prune` directly.

Reproduced on loopback with discovery off. A cache root holding three sequences is registered
with a running daemon, which serves sequence 1 to a fresh consumer (`got daemon statistics`
reports `uploaded 300296 B`); `got cache prune --keep 1` then deletes exactly that pack, 300296
bytes plus its torrent document, without waiting — and `got daemon statistics` still reports
`torrents 3` with the record still `enabled`. A second consumer cloning the same sequence 1 from
the same daemon starves: `Cloning into …` and silence, killed after 60 s. The full transcript is
in [#38](https://github.com/pijalu/gittorent/issues/38).

The failure mode is platform-shaped, like the lock itself: on unix the daemon keeps serving stale
claims — its statistics keep counting the deleted torrent and peers starve; on Windows
`cache.Prune` fails outright, because a file the engine holds open cannot be deleted (see the
sharing-violation notes in [`platforms.md`](platforms.md)).

The blast radius is wider than explicit registrations: a plain `got clone` with default daemon
policy registers its own consumer cache with the daemon as a side effect (the clone's cache root
appears in `got daemon repo list`), so the ordinary consumer who later bounds their cache with
`got cache prune --keep N` can hit this without ever running `got daemon repo add`.

Until it is fixed: `got daemon stop`, prune, then `got daemon start` — the restart rescans the
roots, so what the engine claims matches what the prune left behind.

## What is already production-shaped

Worth stating so the list above is not mistaken for "nothing works":

- **Verification is ordered and tested**: signature, then repo/format, then sequence, then chunk
  digest, then `index-pack` + `fsck`, then refs against the signed map
  (`internal/fetch/fetch.go`), with rollback and equal-sequence conflicts fatal.
- **Crash safety on the publish path**: staging happens in scratch directories with atomic writes
  (`internal/publish/stage.go`, `internal/fsx`), and a failed publication does not advance state
  (`internal/publish/publish_test.go`).
- **Interruption is handled**: every command that touches the network runs under
  `signal.NotifyContext` and exits with a status.
- **Concurrency on the cache is guarded**: `internal/fetch/lock_{unix,windows}.go` takes an exclusive
  lock per cache.
- **The result is plain Git**: a verified bare mirror the user can read with `git` alone, which is the
  strongest durability property the project has.
- **A real network path exists and is proven**: `make e2e-network` clones over the LAN from a different
  kernel, with the announcement and listen behaviour asserted, not assumed.

## Order of work

1. ~~[#8](https://github.com/pijalu/gittorent/issues/8) pointer follow~~ — done.
2. ~~[#13](https://github.com/pijalu/gittorent/issues/13) log hygiene~~ — done.
3. ~~[#9](https://github.com/pijalu/gittorent/issues/9) cache pruning~~ — done.
4. ~~[#10](https://github.com/pijalu/gittorent/issues/10) resource limits~~ — done.
5. ~~[#11](https://github.com/pijalu/gittorent/issues/11) chunk sizing~~ — done.
6. ~~[#12](https://github.com/pijalu/gittorent/issues/12) self-dial~~ — done.
7. ~~[#14](https://github.com/pijalu/gittorent/issues/14) NAT traversal~~, ~~[#15](https://github.com/pijalu/gittorent/issues/15) UPnP mapping~~, ~~[#16](https://github.com/pijalu/gittorent/issues/16) third-party client~~ — done, with `make e2e-nat` and `make e2e-interop`.
8. ~~[#17](https://github.com/pijalu/gittorent/issues/17) a capped seeder starved consumers~~ — done, found by the swarm test.
9. [#38](https://github.com/pijalu/gittorent/issues/38) prune does not coordinate with a running daemon — open, found by the docs audit for the daemon feature.

What the four new proofs changed about this page: the blanket reservation at the bottom (“NAT/hairpin
and public-swarm scale unproven”) is gone. NAT traversal, UPnP port mapping and third-party client
interop are now measured ([`platforms.md`](platforms.md)), and concurrency is asserted by a test that
runs inside `make e2e`. What remains unproven is stated precisely instead of as a category:
real-internet scale, carrier-grade or symmetric NATs, and magnet/DHT-only clients in a public swarm.

Two things deliberately **not** on this list, because they are scope and not defects: anonymous
writes (writes exist and are keyed — `got push` authenticates with the repository's signing key,
[`docs/git.md`](git.md) — so what stays out of scope is a write that needs no key) and private
repositories (BitTorrent has no access control; publishing is public, which `docs/seeding.md` §11
states). Webseeds stay out for the same reason scope beats defect: nobody has to run one. A
tracker is supported rather than mandatory: a refreshed public list is the default, explicit
lists and `--no-tracker` are supported, and nobody has to run a tracker server
([`plan/tracker.md`](plan/tracker.md)).

## Related documents

- [`platforms.md`](platforms.md) — what runs where, and the cross-machine clone proof.
- [`seeding.md`](seeding.md) — the publisher guide: commands, sharing, troubleshooting, security.
- [`concepts.md`](concepts.md) — snapshots, chunks, cache layout, verification order.
- [`decentralization.md`](decentralization.md) — the no-server model and its threat model.
