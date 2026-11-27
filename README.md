# `got` — Git Over Torrent

`got` distributes **public, read-only** Git repositories as signed, immutable snapshots over
BitTorrent: you publish a repository once, and everyone else clones it from peers instead of a
central server. Each publication exports an explicit ref allowlist into a single-file `git
bundle`, hashes it, signs a snapshot with the repository's Ed25519 key, seeds the bundle as a
torrent, and rewrites the one mutable thing in the system — the pointer that names the newest
snapshot and the peers serving it. Consumers verify signature → repository/format → sequence
monotonicity → artifact info-hash + sha256/size → `git bundle verify` → exact ref equality, and
only then let canonical `git` read the result through a remote helper. `got` never reimplements
Git object or pack handling, and it never publishes a live `.git` directory. It is for people
who want a mirror that keeps working when the origin, DNS name or hosting provider does not.

```
publisher:  export refs → bundle → verify → torrent artifact → sign snapshot → seed → pointer
consumer:   resolve pointer → verify signature → download artifact → verify → mirror → upload-pack
```

## Status and limits

Early (`v0.1.2`): the vertical slice is implemented and tested end to end over loopback
torrents (`make e2e` drives real `git` clones, fetches and pulls against a real peer). Read the
limits before you plan a deployment — they are deliberate, load-bearing scope, not bugs:

- **Read-only.** `git push` fails with an explicit error. There is no write path, no PR flow.
- **SHA-1 repositories only.** SHA-256 repositories are refused at init and at publish.
- **Loopback peers only in this build.** Peer addresses are validated and non-loopback peers are
  rejected, and the torrent client runs with NoDHT, no trackers, no PEX/uTP. A publication is
  therefore consumable on the publishing machine (or where the same files are visible) until
  milestone M7 adds the BEP-44/46 DHT pointer. Public-swarm/NAT/third-party-client
  interoperability is **not proven**.
- **Pointer resolution is local-filesystem.** The `pointer.Resolver` interface exists so HTTP and
  DHT resolvers can land behind it; only the `file` resolver ships today.
- **Public swarms leak peer IPs.** Torrents carry no access control: every peer can see other
  peers' addresses. Publish public repositories only; there is no private mode.
- **Refused loudly, never partially published:** shallow/partial repositories, alternates,
  symlinks inside artifacts, LFS payload expectations, oversized metainfo, unsupported object
  formats. Full bundles only; delta emission is M8.

Normative protocol decisions live in [`docs/plan.md`](docs/plan.md); the evidence-backed spec
that the plan reviews is [`docs/feasibility.md`](docs/feasibility.md).

## Who should read what

| You want to… | Read |
| --- | --- |
| publish a repository and keep it seeded | [`docs/seeding.md`](docs/seeding.md) — full guide, every command and error |
| clone, fetch and pull a published repository | this file, [Clone and update](#clone-and-update) |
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

Prebuilt archives for linux/darwin on amd64/arm64 with a `SHA256SUMS` file are attached to each
GitHub release; see [`AGENTS.md`](AGENTS.md) for the release procedure.

## How it works

One publication writes four objects: an immutable single-file **bundle** built from an explicit
ref allowlist in a staging directory (the live `.git` directory is never published), **torrent
metainfo** for that bundle, a **signed snapshot** naming the repository ID, a monotonic
`sequence`, the refs map and each artifact's info-hash + sha256 + size, and the single mutable
**pointer** that names the newest snapshot plus the peers serving it. The pointer is rewritten
last, after the artifact is staged, hashed and seeding.

Consumers resolve the pointer, verify in the fixed order below, keep a verified bare mirror and
serve it to `git upload-pack` through `cmd/git-remote-got`. Their cache lives in
`$GOT_CACHE`, else `$XDG_CACHE_HOME/got`, else `~/.cache/got`, one directory per repository ID:

```
~/.cache/got/repos/got1dxy6zo45ewhdfw5qzipj3zsbllr5hhjogwolsux7qlscbxmgbqia
  mirror.git/            verified bare mirror; upload-pack serves this
  snapshots/<sequence>.json  verified snapshot history
  artifacts/<infohash>   downloaded bundle artifacts
  state.json             highest verified sequence + digest (rollback guard)
  lock                   one fetch at a time per repository
```

`state.json` is the rollback guard: a snapshot whose sequence is lower than the recorded one, or
equal with a different digest, is refused before any artifact is touched.

## Publish (short version)

The complete publisher guide — key handling, what lands in `.git/got`, re-seeding, the
cross-machine caveat, troubleshooting — is [`docs/seeding.md`](docs/seeding.md).

```sh
cd /tmp/got-demo2
got init --repo demo                         # once: creates the Ed25519 repository key
got publish --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

```
repository got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa
sequence 1
infohash c38d7244c528f5d97f9461bc3918f21187e86978
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:54802]
serving; press ctrl-c to stop
```

Commit and publish again to move the sequence; `got serve` re-seeds the last publication
without minting a new one. Freshness is always `sequence`, never a timestamp. Losing
`.git/got/keys/repository.ed25519` loses the identity — consumers reject snapshots from a
different repository ID.

## Clone and update

`got clone` is a thin wrapper around `git clone got::<pointer>`; the clone's remote stays the
pointer, so ordinary `git fetch`/`git pull` afterwards re-resolve it and fast-forward:

```sh
cd /tmp/got-demo2
got clone --pointer /tmp/got-demo2/pointer.json /tmp/got-demo2/work
cd /tmp/got-demo2/work
git pull --ff-only
```

```
From got::/tmp/got-demo2/pointer.json
   a848f20..6fff8a9  main       -> origin/main
Updating a848f20..6fff8a9
Fast-forward
 README.md | 1 +
 1 file changed, 1 insertion(+)
```

If the cache already holds that exact snapshot nothing is transferred (`Already up to date.`).
Pin the identity with `got resolve --id`, inspect what a consumer would trust with
`got resolve --pointer`, and remember that fetching requires a reachable seeder: with the
publisher stopped, the pull fails until `got serve` runs again.

## Security model

Every consumer verifies, in order: Ed25519 signature → repository/format → sequence
monotonicity → artifact info-hash and sha256/size → `git bundle verify` → applied refs equal the
signed refs map. Rollback and equal-sequence conflicts are fatal. Publishing is read-only by
design: `git push` fails with an explicit error.

Trust rests on the repository key, not on the transport: a pointer is unauthenticated input, so
a hostile pointer cannot inject content — signature, digests and info-hash decide what gets
applied. Torrents add no privacy: publishing exposes peer addresses and there is no access
control.

## Documentation

- [`docs/seeding.md`](docs/seeding.md) — publish, update, re-seed, share, troubleshoot.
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
