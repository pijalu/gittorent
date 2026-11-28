# `got` — Git Over Torrent

**Your repository, without a server.** `got` publishes a Git repository once and lets everyone
clone it from each other over BitTorrent instead of from one host. What a consumer downloads is
not trusted because of where it came from: the publisher signs a snapshot of the repository, and
every clone verifies that signature, the chunk checksums and a full Git integrity check before a
single object reaches your working copy.

You get a mirror that keeps working when the origin, the DNS name or the hosting provider does
not — as long as someone, anywhere, still seeds.

- **Read-only by design.** `got` distributes repositories; `git push` is refused with a clear
  error. It is not a forge and not a replacement for your write workflow.
- **Public by design.** Torrents carry no access control and expose peer addresses. Publish
  public repositories only.
- **No server in the path.** No tracker, no index, no account, no official seeder.

Project site: <https://pijalu.github.io/gittorent/>

## Thirty seconds, real output

A screenshot of the same quick start on the [project page](https://pijalu.github.io/gittorent/#quickstart)
(rendered from this repository's own demo run):

![got quick start: init, publish, clone and pull with real output](docs/assets/quickstart.png)

A repository is published from the source machine (this is an actual run, trimmed to the lines
that matter):

```console
$ got init --user "You <you@example.com>"
repository got1wo5bib4ivplrie3wvqbluzgplqpnbric55eotuhrr3zokohxkceq
key /tmp/got-demo/src/.git/got/keys/repository.ed25519

$ got add README.md && got commit -m "first commit"
5cf65b7d480b7a1bf4b30574c9385541ccae7a0e

$ got publish --pointer /tmp/got-demo/pointer.json
repository got1wo5bib4ivplrie3wvqbluzgplqpnbric55eotuhrr3zokohxkceq
sequence 1
chunks 1 (new 1, already staged 0)
infohash e2f21400a5e0ba525cd04ecbd8df3a9eed2f49fc
magnet magnet:?xt=urn:btih:e2f21400a5e0ba525cd04ecbd8df3a9eed2f49fc&dn=got1wo…ceq.1.snapshot.json&xl=801&x.pe=127.0.0.1:49641
pointer /tmp/got-demo/pointer.json
seeders [127.0.0.1:49641]
serving; press ctrl-c to stop
```

`got publish` stays in the foreground on purpose: that process **is** the swarm, so keep it
running while others clone.

Anyone who has the pointer file, the magnet link or the repository name clones it — verifying
everything on the way in:

```console
$ got clone --pointer /tmp/got-demo/pointer.json copy
Cloning into '/tmp/got-demo/copy'...
$ cd copy && git log --oneline
5cf65b7 first commit
```

Publishing again moves the repository forward; consumers just `git pull`:

```console
$ got publish --pointer /tmp/got-demo/pointer.json     # after the next commit, in the source
sequence 2

$ git pull --ff-only                                  # in the clone
From got::/tmp/got-demo/pointer.json
   5cf65b7..8227e43  main       -> origin/main
Updating 5cf65b7..8227e43
Fast-forward
 README.md | 1 +
 1 file changed, 1 insertion(+)
```

Every clone and every pull prints what it verified, including a cache hit instead of pretending
the publisher answered:

```console
$ got resolve --pointer /tmp/got-demo/pointer.json
repository got1wo5bib4ivplrie3wvqbluzgplqpnbric55eotuhrr3zokohxkceq
sequence 2
digest 1e1ffe0c3f2026155d7309f3370e43d5117493e4956fc590c5f2e2470fdd7778
head refs/heads/main 8227e43cd2bcef2e664df2b8f79bfdf519e95f14
cached false
ref refs/heads/main 8227e43cd2bcef2e664df2b8f79bfdf519e95f14
artifact 4440cb124321cb04e22020c7ef595f16435330fe 985e612890ca03859139056c1f2e198b5d9c0e61aee1d45a6a8ed4b0369975af 530 bytes
```

## Five things worth knowing

1. **A key is the identity.** `got init` creates an Ed25519 repository key (one human-readable
   `got1…` name per repository). Lose the key and consumers treat the project as a different
   repository; never commit it.
2. **Content, not copies.** A publication is split into Git pack **chunks** named after the
   SHA-256 of their bytes, so identical objects are always the same torrent. A fork republishes
   only the chunks it added, and a peer holding only the upstream's chunks helps its clone.
3. **Freshness is a number.** Each publication signs a snapshot with a `sequence`. Rollback and
   equal-sequence conflicts are refused — timestamps never decide anything.
4. **Three ways to share.** A pointer file (a path), a magnet link (self-contained address of the
   signed snapshot), or a repository name resolved through the DHT. All three are hints: the
   signature decides what is accepted.
5. **Git is optional.** `got` is an all-in-one client: `init`, `add`, `commit`, `log`, `diff`,
   `branch`, `merge`, `tag`, `publish`, `clone`, `fetch`, `pull` work with **no `git` binary on
   `PATH`**. When git is installed, `got` uses it as the authoritative engine.

## Install

Requires **Go ≥ 1.27** (and **git ≥ 2.40** for the test suite and for `git clone got://…`; the
`got` binary itself needs no git).

```sh
go install github.com/pijalu/gittorent/cmd/got@latest
go install github.com/pijalu/gittorent/cmd/git-remote-got@latest
```

Both binaries are needed: `got clone` drives `git-remote-got`, which must sit next to `got` or on
`PATH`. From a checkout use `make build` (`./bin/`) or `make install`. Prebuilt archives for
macOS, Linux and Windows on amd64/arm64 with `SHA256SUMS` are attached to every release.

```console
$ got version
got v0.1.2
```

## Everyday commands

| you want to… | command |
| --- | --- |
| start a repository (and its signing key) | `got init --user "You <you@example.com>"` |
| work as usual | `got add .` · `got commit -m "msg"` · `got status` · `got log --oneline` · `got diff` |
| branch, merge, tag, remotes | `got branch topic` · `got checkout topic` · `got merge topic` · `got tag -m "release" v1` · `got remote add origin URL` |
| publish a snapshot and seed it | `got publish --pointer pointer.json` |
| re-seed the last publication | `got serve --pointer pointer.json` |
| serve everything this cache holds | `got seed` |
| clone from a pointer, a magnet or a name | `got clone --pointer p.json dir` · `got clone --magnet 'magnet:?xt=…' dir` · `got clone --id got1… dir` |
| check what a locator would give you | `got resolve --pointer p.json` |
| read the manual | `got help`, `got help commit` |

Notes that save an afternoon: flags are Go-style, so it is `got commit -a -m "msg"`, never
`-am`; `got merge` fast-forwards or refuses (no merge commits); there is no `push`, `rebase`,
`reset`, `stash` or `cherry-pick`; and running any command from a subdirectory applies it to the
repository that contains it, as git does.

## Where to go next

The README stops at "it works, here is how to drive it". Everything else has its own document:

| You want to… | Read |
| --- | --- |
| understand how it works before trusting it | [`docs/concepts.md`](docs/concepts.md) — snapshots, chunks, cache layout, verification order, security model |
| publish, re-seed, share and troubleshoot | [`docs/seeding.md`](docs/seeding.md) — the publisher guide, every command and error |
| know why there is no server and what that costs | [`docs/decentralization.md`](docs/decentralization.md) — identity, discovery, threat model, offline behaviour |
| run it on macOS, Linux or Windows | [`docs/platforms.md`](docs/platforms.md) — per-target test status and platform-specific code |
| drive `got` from an AI agent | [`skills/got/SKILL.md`](skills/got/SKILL.md) — a ready-made agent skill |
| change the code | [`AGENTS.md`](AGENTS.md) + [`docs/plan.md`](docs/plan.md) — ground rules and normative decisions |
| check the dependency licenses | [`docs/licensing.md`](docs/licensing.md) — audit of every compiled module |

## Status and limits

Early (`v0.1.2`) but honest: the whole vertical slice is implemented and tested end to end
against real `git` over loopback torrents. These limits are deliberate scope, not bugs:

- **Read-only.** No write path; `git push` fails with an explicit error.
- **SHA-1 repositories only.** SHA-256 repositories are refused at init and at publish.
- **Loopback peers only in this build.** Discovery (DHT) works, but peer addresses are validated
  and non-loopback ones rejected, so a publication is consumable on the publishing machine.
  Public-swarm, NAT and third-party-client interoperability is **not proven**.
- **Nothing is private.** Publishing exposes peer addresses; there is no access control.
- **Refused loudly, never half-published:** shallow or partial repositories, alternates, symlinks
  inside artifacts, LFS payloads, oversized metainfo.

## Platform support

`got` and `git-remote-got` build and run on **macOS, Linux and Windows** (amd64 + arm64); `make
check` cross-compiles all six targets and the Windows job runs natively in CI. Details, including
the two behaviours behind build tags and the per-target test matrix:
[`docs/platforms.md`](docs/platforms.md).

## Contributing

Read [`AGENTS.md`](AGENTS.md) first, then:

```sh
make tools    # pinned lint toolchain
make check    # vet + lint + license gate + unit tests + cross-build
make e2e      # clone/fetch/pull against real git over loopback torrents
```

Both must be green before a commit is proposed; CI runs exactly those commands on
`ubuntu-latest`, `macos-latest` and `windows-latest`. Complexity and file size are enforced, every
Go file needs an SPDX header, and dependency changes require updating
[`docs/licensing.md`](docs/licensing.md) in the same commit.

## License

Copyright (C) 2026 Pierre Poissinger. `got` is free software under the
**GNU General Public License, version 3 or later** (`GPL-3.0-or-later`) — see [`LICENSE`](LICENSE)
and the dependency audit in [`docs/licensing.md`](docs/licensing.md). Distributed in the hope that
it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY
or FITNESS FOR A PARTICULAR PURPOSE.
