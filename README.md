# `got` — Git Over Torrent

`got` distributes **public, read-only** Git repositories as signed, immutable snapshots over
BitTorrent: you publish a repository once, and everyone else clones it from peers instead of a
central server. Each publication splits the objects reachable from an explicit ref allowlist into
content-addressed Git pack **chunks**, verifies the chunks reconstruct that ref state, describes
each chunk as its own torrent, signs a snapshot with the repository's Ed25519 key, and rewrites
the one mutable thing in the system — the pointer that names the newest snapshot and the peers
serving it. Consumers verify signature → repository/format → sequence monotonicity → per-chunk
info-hash + sha256/size → `git index-pack` + `git fsck --strict` → exact ref equality, and only
then let canonical `git` read the result through a remote helper. `got` never reimplements Git
object or pack handling, and it never publishes a live `.git` directory. It is for people who
want a mirror that keeps working when the origin, DNS name or hosting provider does not.

```
publisher:  plan objects → chunk packs → verify → torrent per chunk → sign snapshot → seed → pointer
consumer:   resolve pointer → verify signature → download missing chunks → index-pack → mirror → upload-pack
```

Chunks are the reason a fork is cheap: a chunk's name is the SHA-256 of its bytes, so any
repository that holds the same objects derives the same torrent and the same info-hash. Publishing
a fork re-publishes only the chunks it actually added, and a peer that holds only the upstream's
chunks can still serve most of a fork clone.

## Status and limits

Early (`v0.1.2`): the vertical slice is implemented and tested end to end over loopback
torrents (`make e2e` drives real `git` clones, fetches and pulls against a real peer). Read the
limits before you plan a deployment — they are deliberate, load-bearing scope, not bugs:

- **Read-only.** `git push` fails with an explicit error. There is no write path, no PR flow.
- **SHA-1 repositories only.** SHA-256 repositories are refused at init and at publish.
- **Loopback peers only in this build.** Peer addresses are validated and non-loopback peers are
  rejected, and the torrent client runs with NoDHT, no trackers, no PEX/uTP. Name resolution does
  go through the DHT (milestone M7), but the *bytes* still travel between loopback peers, so a
  publication is consumable on the publishing machine. Public-swarm/NAT/third-party-client
  interoperability is **not proven**.
- **Discovery is by name now.** A remote may be a pointer file, a magnet link, or a bare
  repository id (`got1…`), which `got` resolves through a signed BEP-44 DHT item — no server, no
  registry. `GOT_DHT=off` (or `--offline`) switches discovery off; `--bootstrap NODE` points a
  client at a private DHT instead of the public routers.
- **Public swarms leak peer IPs.** Torrents carry no access control: every peer can see other
  peers' addresses. Publish public repositories only; there is no private mode.
- **Refused loudly, never partially published:** shallow/partial repositories, alternates,
  symlinks inside artifacts, LFS payload expectations, oversized metainfo, unsupported object
  formats. Chunks are whole packs; delta emission between sequences is M8.

Normative protocol decisions live in [`docs/plan.md`](docs/plan.md); the evidence-backed spec
that the plan reviews is [`docs/feasibility.md`](docs/feasibility.md).

## Who should read what

| You want to… | Read |
| --- | --- |
| publish a repository and keep it seeded | [`docs/seeding.md`](docs/seeding.md) — full guide, every command and error |
| clone, fetch and pull a published repository | this file, [Clone and update](#clone-and-update) |
| run it on macOS, Linux or Windows | [`docs/platforms.md`](docs/platforms.md) — test status per target and the platform-specific code |
| change the code | [`AGENTS.md`](AGENTS.md) + [`docs/plan.md`](docs/plan.md) |

## Install

Requires **Go ≥ 1.27** (see `go.mod`) and **git ≥ 2.40** (`internal/gitx.MinVersion`) on `PATH`.
Both binaries are needed: `got clone` drives `git-remote-got`, and expects it beside `got` or
on `PATH`.

From the module path (no checkout, resolves the `v0.1.2` tag through the module proxy):

```sh
GOBIN=/tmp/gobin-test go install github.com/pijalu/gittorent/cmd/got@latest
/tmp/gobin-test/got version
```

```
go: downloading github.com/pijalu/gittorent v0.1.2
got v0.1.2
```

Install both binaries without the temp `GOBIN` prefix:

```sh
go install github.com/pijalu/gittorent/cmd/got@latest
go install github.com/pijalu/gittorent/cmd/git-remote-got@latest
```

From a checkout:

```sh
make build    # ./bin/got and ./bin/git-remote-got
make install  # both into $(go env GOBIN), else $(go env GOPATH)/bin
```

```
go install -ldflags "-X github.com/pijalu/gittorent/internal/version.stamped=v0.1.2" ./cmd/got ./cmd/git-remote-got
got v0.1.2
```

`got version` reports, in order of preference: the version stamped by `make install`/`make
build`, the module version embedded by `go install module@version`, else `devel`.

Prebuilt archives for macOS, Linux and Windows on amd64/arm64 with a `SHA256SUMS` file are attached
to each GitHub release (`.tar.gz` on unix, `.zip` with `.exe` binaries on Windows); see
[`AGENTS.md`](AGENTS.md) for the release procedure.

## Platform support

`got` and `git-remote-got` build and run on **macOS, Linux and Windows** (amd64 and arm64). One
`make check` covers all of them: it cross-compiles every target and vets the Windows test files, so
a POSIX-only slip fails locally instead of on a user's machine.

| platform | build | unit tests | e2e |
| --- | --- | --- | --- |
| macOS arm64 | native | yes | yes |
| macOS amd64 | cross | cross-compiled only | — |
| Linux amd64 | native | yes | yes |
| Linux arm64 | cross | yes (linux/arm64 container; one DHT test open) | — |
| Windows amd64 | native | yes (CI `windows-latest`) | not yet |
| Windows arm64 | cross | cross-compiled only | — |

Only two behaviours need build tags — the per-repository cache lock (`flock` vs `LockFileEx`) and
the key permission gate, which cannot be expressed on Windows — and both are documented with the
rest of the per-platform differences in [`docs/platforms.md`](docs/platforms.md). Nothing invokes a
shell: git is exec'd directly or not needed at all (M18).

## How it works

One publication writes a set of immutable **chunk** files — self-contained Git packs, one torrent
each, named after the SHA-256 of their bytes — built from an explicit ref allowlist in a staging
directory (the live `.git` directory is never published), **torrent metainfo** per chunk, a
**signed snapshot** naming the repository ID, a monotonic `sequence`, the refs map and each
chunk's info-hash + sha256 + size, a **separate torrent whose only content is that snapshot
document**, and the single mutable **pointer** that names the newest snapshot plus the peers
serving it. The snapshot torrent is what makes a **magnet link**
possible: the info-hash of the snapshot's own bytes is the whole locator, so nothing mutable has
to be transmitted. Everything is rewritten last-writer-safe: the pointer is published only after
the artifacts are staged, hashed and seeding.

Consumers resolve either a magnet link or a pointer, verify in the fixed order below, keep a
verified bare mirror and serve it to `git upload-pack` through `cmd/git-remote-got`. Their cache
lives in `$GOT_CACHE`, else `$XDG_CACHE_HOME/got`, else `~/.cache/got`, one directory per
repository ID:

```
~/.cache/got/repos/got1dxy6zo45ewhdfw5qzipj3zsbllr5hhjogwolsux7qlscbxmgbqia
  mirror.git/            verified bare mirror; upload-pack serves this
  snapshots/<sequence>.json  verified snapshot history
  state.json             highest verified sequence + digest (rollback guard)
  lock                   one fetch at a time per repository
~/.cache/got/chunks/chunk-<sha256>.pack    content-addressed chunk store, shared by every
                                           repository in this cache root: cloning a fork after
                                           its upstream downloads only the new chunks
~/.cache/got/magnets/<snapshot-infohash>/  snapshot torrent data dir (magnet path only)
```

`state.json` is the rollback guard: a snapshot whose sequence is lower than the recorded one, or
equal with a different digest, is refused before any artifact is touched.

## Local Git commands

The everyday local Git vocabulary works in-process through
[`go-git`](https://github.com/go-git/go-git), so nothing here needs a `git` binary on `PATH`:

```sh
got init --branch main --user "You <you@example.com>"   # create the repository (and the signing key)
got add README.md && got commit -m "first commit"      # --amend to replace the last one
got log --oneline            got status            got diff
got diff --cached            got show HEAD         got diff HEAD~1 HEAD
got branch topic             got checkout topic    got switch -c next
got merge topic              got tag -m "release" v1
got remote add origin https://example.com/repo.git
```

The repository it writes is an ordinary one: canonical `git` opens it without repair, and
`git fsck --strict` stays clean — the interoperability requirement in
[`docs/plan.md` §3.4](docs/plan.md).

`diff` with no revision is the worktree, `--cached` is the index, and two revisions compare history.
`merge` is fast-forward only and refuses a diverged branch with the reason — merge commits are out
of scope (plan.md §6). A repository `got` cannot serve is refused by name: SHA-256 object format,
shallow history, and alternates. Run from a subdirectory, every command applies to the repository
that contains it, as canonical git does.

## Git is optional

`got` is an all-in-one Git client, not a wrapper: nothing above needs a `git` binary, including
`publish`, `resolve` and `clone`. If `git` is installed, `got` uses it — it is the reference
implementation and the authoritative path — so on a machine with git the bytes and the checks are
canonical git's. On a machine without git, the built-in [go-git](https://github.com/go-git/go-git)
engine answers the same questions: pack assembly, pack indexing, ref reconciliation and a
re-hash-based integrity check, in the same verification order, with the same refusals (a thin pack
is still a thin pack).

```sh
$ PATH=/usr/bin:/bin got init --user "You <you@example.com>"   # no git in that PATH
$ got add . && got commit -m "first commit" && got publish --pointer p.json
$ got clone --pointer p.json ./copy                            # verified bare mirror, no git needed
```

Two consequences worth knowing, both stated in [`docs/plan.md` M18](docs/plan.md):

- **Pack bytes are deterministic per engine, not across engines.** The same objects packed by
  canonical git and by the built-in engine are both valid packs producing different chunk names,
  so a publication's chunk info-hashes depend on the engine that built it. That is safe — the
  snapshot signs the digests it produced and a consumer checks them — but a fork seeds its
  upstream's chunks only when it publishes with the same engine.
- **`git clone got://<repo>` still needs git**, because that client *is* git: the remote helper
  serves the verified mirror through canonical `git upload-pack`. Cloning with `got clone` has no
  such requirement.

Without git, the integrity check is got's own re-hash walk (every object reachable from every ref
decoded and hashed back to its id). It is what a git-less client can still run; the canonical
`git fsck --strict` gate remains part of the test suite, so the interoperability claim stays
checked by real git.


### Asking the binary

Each command documents itself, so the manual is never a version behind the code:

```sh
$ got help                    # the command list
$ got help commit             # synopsis, the notes that matter, and every flag
$ got commit --help           # the same text — `-h` works too
$ got help nosuch             # got: no help topic for "nosuch"; run `got help` for the list
```

What the local client deliberately does not do, so nobody looks for it: no `push` (publication
replaces it and it is read-only), no merge commits (`merge` fast-forwards or refuses), and no
`rebase`, `reset`, `stash`, `cherry-pick`, submodules or hooks. History rewriting is limited to
`commit --amend`. Everything else in the list above is genuinely implemented, and everything it
writes is a repository canonical `git` opens without repair.

Exit codes are the conventional ones: `0` when the command did what it was asked, `1` when it did
not, with one line on stderr prefixed `got: ` saying why — a diverged `merge`, a missing
repository, a flag it does not know. Nothing prints a usage dump you did not ask for; `got help`
and `got COMMAND --help` are the only paths to it.

A whole workflow, `got` alone, from empty directory to a clone on another machine:

```sh
mkdir demo && cd demo
got init --user "You <you@example.com>"     # repository, default branch, signing key
got add . && got commit -m "first commit"
got branch topic && got checkout topic && got commit -m "work on topic"
got checkout main && got merge topic       # fast-forward
got tag -m "release one" v1
got log --oneline && got diff HEAD~1 HEAD
got publish --pointer /tmp/demo.json       # seeds until ctrl-c
got clone --pointer /tmp/demo.json /tmp/demo-copy   # in another shell
```

## Publish (short version)

The complete publisher guide — key handling, what lands in `.git/got`, re-seeding, the
cross-machine caveat, troubleshooting — is [`docs/seeding.md`](docs/seeding.md).

```sh
cd /tmp/got-g6/demo
got init --repo .                            # once: creates the Ed25519 repository key
got publish --repo . --pointer /tmp/got-g6/p1.json --listen 127.0.0.1:0
```

```
repository got13czamzoh5i5qo3hf2xlfrv7sufckahqa62m2iuswhgp3kt2zu3ya
sequence 1
chunks 2 (new 2, already staged 0)
infohash e63d661cf79fefccb10f67c05832902444ac14cf
magnet magnet:?xt=urn:btih:e63d661cf79fefccb10f67c05832902444ac14cf&dn=got13czamzoh5i5qo3hf2xlfrv7sufckahqa62m2iuswhgp3kt2zu3ya.1.snapshot.json&xl=1059&x.pe=127.0.0.1:57197
pointer /tmp/got-g6/p1.json
seeders [127.0.0.1:57197]
serving; press ctrl-c to stop
```

Two info-hashes appear, on purpose: `infohash` is the info-hash of the **snapshot document's own
torrent**, and the magnet's `xt` is that same info-hash. The magnet is what you share
(§ [Share by magnet](#share-by-magnet)); the pointer path is the local convenience file.
`got resolve --pointer` lists the chunk artifacts the snapshot signs:

```
$ got resolve --pointer /tmp/got-g6/p1.json
repository got13czamzoh5i5qo3hf2xlfrv7sufckahqa62m2iuswhgp3kt2zu3ya
sequence 1
digest 64b6ba06f64c14c7aa7082e34943b1dfa0b2c2e279277c2fe215b813eed2e8ec
head refs/heads/main 522464a233072fb28d78b9bf1c850ca23df9d6ef
cached false
ref refs/heads/main 522464a233072fb28d78b9bf1c850ca23df9d6ef
artifact e6596ab56b04906272692d6a73ffc427b6712a46 ac52adc1cf2c8d355217e2524c9a7c9806b33c1543b4fe3497da4573e63cc7af 2001542 bytes
artifact 3fb36a6a330b284c1478bf60c2b4a22428d3d874 1abc4826817d63ff2e0d6f6d58e7c585bc6bbddc2daa4ee787dbb849fa0d259c 400468 bytes
```

A fork of that repository publishes its own snapshot and keeps the upstream's first chunk, which
is why nothing in the swarm is re-uploaded for it:

```
$ git clone demo fork && cd fork && …            # add two commits, then got init --repo .
$ got publish --repo . --pointer /tmp/got-g6/p2.json --listen 127.0.0.1:0
repository got1b52mifrhjre2vxzi4lqxg4tjn6rqk25bl34ava2yg2byfchjdwkq
sequence 1
chunks 2 (new 2, already staged 0)
…
$ got resolve --pointer /tmp/got-g6/p2.json | grep artifact
artifact e6596ab56b04906272692d6a73ffc427b6712a46 ac52adc1cf2c8d355217e2524c9a7c9806b33c1543b4fe3497da4573e63cc7af 2001542 bytes
artifact 92540e70a2a6efa4fe9bb0803c210fe181e28bd9 b111c54251c6bdfae7793bfb947d061a4333881d926eaaf9d87401263a26ce26 1201082 bytes
```

`e6596ab5…` is the *same* torrent — same info-hash, same SHA-256 — in both repositories, so any
peer holding the upstream's chunks serves the fork's clone too.

Commit and publish again to move the sequence; `got serve` re-seeds the last publication
without minting a new one (and prints the same magnet link against the new seeder address).
Freshness is always `sequence`, never a timestamp. Losing
`.git/got/keys/repository.ed25519` loses the identity — consumers reject snapshots from a
different repository ID.

## Share by magnet

A pointer file is a side channel: someone has to hand it over, and it is rewritten every
publication. A magnet link has neither problem. The signed snapshot is published as its own
single-file immutable torrent named `<repositoryID>.<sequence>.snapshot.json`, so the info-hash
of those exact bytes *is* the address. The link also carries the publisher's addresses as
`x.pe` hints, which is how a client fetches the snapshot and its artifacts without any other
input:

```sh
cd /tmp/got-mdemo
got clone --magnet 'magnet:?xt=urn:btih:91da1583a2251f4e7d587be2228548063fba97de&dn=got1y2dcdzniryjfqzl4jwpzbgqlevigk3pj3dx6663sx2625johvxva.1.snapshot.json&xl=803&x.pe=127.0.0.1:55952' /tmp/got-mdemo/work
```

```
Cloning into '/tmp/got-mdemo/work'...
```

```sh
cd /tmp/got-mdemo/work
git fsck --strict --no-dangling --no-progress && git log --oneline
```

```
56d32da initial commit
```

`got resolve --magnet` shows what a consumer verified, and marks a cache hit instead of
pretending the publisher answered:

```sh
got resolve --magnet 'magnet:?xt=urn:btih:91da1583a2251f4e7d587be2228548063fba97de&dn=got1y2dcdzniryjfqzl4jwpzbgqlevigk3pj3dx6663sx2625johvxva.1.snapshot.json&xl=803&x.pe=127.0.0.1:55952'
```

```
repository got1y2dcdzniryjfqzl4jwpzbgqlevigk3pj3dx6663sx2625johvxva
sequence 1
digest b802a2ac96215e775038739c3eba593e3a2647ff7051b463a8c4fb4de36654a5
head refs/heads/main 56d32da83a21f64155f7b02054666f583959b391
cached false
ref refs/heads/main 56d32da83a21f64155f7b02054666f583959b391
artifact 4711f2523f016c3493a42c743ba409f2e78d247f 21223df01291b6278d383b563c2a3417d39aed318889ff6e57cc559bada2dbfa 287 bytes
```

A magnet is a **hint, never a trust root**. It carries an info-hash and peer addresses; the
snapshot signature and the signed digests still decide what gets applied, in the same order as
the pointer path. A hostile link can therefore only make a client fetch bytes that fail
verification:

```sh
got resolve --magnet 'magnet:?xt=urn:btmh:1220deadbeef&x.pe=127.0.0.1:6881'
```

```
got: invalid magnet link: xt "urn:btmh:1220deadbeef" is not a urn:btih: info-hash (v2/urn:btmh links are not supported)
```

Magnet v1 is deliberately strict: `xt` must be one `urn:btih` hash (40 hex or 32 base32),
`x.pe` must be at least one loopback address in this build, and tracker/webseed/discovery
parameters (`tr`, `ws`, `as`, `xs`) are rejected with that reason instead of being ignored —
nothing here would honour them. A magnet shares a torrent with someone who already has the link;
turning a bare repository ID into one is the DHT path (`got clone --id got1…`, milestone M7). The
pointer path keeps working unchanged; the magnet path adds a way to share, the DHT path a way to
find by name.

## Clone and update

`got clone` is a thin wrapper around `git clone got::<pointer>` (or `got::magnet:?...`); the
clone's remote stays that locator, so ordinary `git fetch`/`git pull` afterwards re-resolve it
and fast-forward:

```sh
cd /tmp/got-mdemo
got clone --pointer /tmp/got-mdemo/pointer.json /tmp/got-mdemo/work3
cd /tmp/got-mdemo/work3
git pull --ff-only
```

```
From got::/tmp/got-mdemo/pointer.json
   56d32da..ee4fc7a  main       -> origin/main
Updating 56d32da..ee4fc7a
Fast-forward
 README.md | 1 +
 1 file changed, 1 insertion(+)
```

If the cache already holds that exact snapshot nothing is transferred:

```
git pull --ff-only
Already up to date.
```

Pin the identity with `got resolve --id`, inspect what a consumer would trust with
`got resolve --pointer`, and remember that fetching requires a reachable seeder: with the
publisher stopped, a magnet that was resolved once still reports its cached snapshot
(`cached true`), while a fresh pull fails until `got serve` runs again.

## Be a peer, not just a leecher

Every chunk you verified stays servable, so seeding costs you nothing but uptime and bandwidth:

```sh
got seed --cache ~/.cache/got          # serve and announce everything this cache holds
got clone --peer 127.0.0.1:6881 got1… work   # dial one address, no discovery needed
```

That is the consumer half of the swarm. A node that only downloads is a cost to the network;
`got seed` is what makes the network work with nobody's server in it, and a partial holder — the
chunks you happen to have — is useful, because peers merge their sources per chunk. `got publish`
and `got serve` already announce what they seed, every 30 minutes, and stop announcing when they
exit. See [`docs/seeding.md`](docs/seeding.md) §7a for what a cache node serves and what it costs.

## Security model

Every consumer verifies, in order: Ed25519 signature → repository/format → sequence
monotonicity → per-chunk info-hash and sha256/size → `git index-pack` + `git fsck --strict` →
applied refs equal the signed refs map. On the magnet path the same order runs after the snapshot torrent's bytes are
bound to the link's info-hash by the torrent piece hashes, which is why a hostile link fails at
the signature stage and a renamed snapshot torrent fails the name/content cross-check. Rollback
and equal-sequence conflicts are fatal. Publishing is read-only by design: `git push` fails with
an explicit error.

Trust rests on the repository key, not on the transport: a pointer or a magnet link is
unauthenticated input, so a hostile one cannot inject content — signature, digests and info-hash
decide what gets applied. Torrents add no privacy: publishing exposes peer addresses and there is
no access control.

## Documentation

- [`docs/seeding.md`](docs/seeding.md) — publish, update, re-seed, share, troubleshoot.
- [`docs/decentralization.md`](docs/decentralization.md) — the no-server model: identity,
  discovery, trust, threat model, offline behaviour, and what is shipped versus specified.
- [`docs/plan.md`](docs/plan.md) — normative decisions, contracts, milestones.
- [`docs/feasibility.md`](docs/feasibility.md) — evidence-backed spec (research output).
- [`docs/licensing.md`](docs/licensing.md) — license audit of every dependency.
- [`AGENTS.md`](AGENTS.md) — ground rules and conventions for changing the code.

## Contributing

Read [`AGENTS.md`](AGENTS.md) first: canonical `git` owns Git semantics, artifacts are
immutable, verification order is fixed, and unsupported inputs are refused loudly. Then one
command proves a working tree:

```sh
make tools    # install the pinned lint toolchain (staticcheck, gocognit, gocyclo)
make check    # vet + lint + license gate + unit tests
make e2e      # clone/fetch/pull against real git over loopback torrents
```

`make check` and `make e2e` must both be green before a commit is proposed; CI runs exactly
those commands on `ubuntu-latest` and `macos-latest` (`.github/workflows/ci.yml`). Complexity
(`gocyclo` ≤ 12, `gocognit` ≤ 15) and file size (warn > 500 lines, fail > 1000) are enforced,
and every tracked Go file outside `research/` needs the
`SPDX-License-Identifier: GPL-3.0-or-later` header. Dependency changes require updating
[`docs/licensing.md`](docs/licensing.md) in the same commit.

Project site: <https://pijalu.github.io/gittorent/> (built from `docs/`).

## License

Copyright (C) 2026 Pierre Poissinger.

`got` is free software: you can redistribute it and/or modify it under the terms of the
**GNU General Public License, version 3 or (at your option) any later version**
(`GPL-3.0-or-later`). See [`LICENSE`](LICENSE) for the full text, and
[`docs/licensing.md`](docs/licensing.md) for the dependency-license audit.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY;
without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.
