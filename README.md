# `got` — Git Over Torrent

**Your repository, without a server.** `got` publishes a Git repository once and lets everyone
clone it from each other over BitTorrent instead of from one host. What a consumer downloads is
not trusted because of where it came from: the publisher signs a snapshot with ML-DSA-87, and
every clone verifies that signature, the chunk checksums and a full Git integrity check before a
single object reaches your working copy.

You get a mirror that keeps working when the origin, the DNS name or the hosting provider does
not — as long as someone, anywhere, still seeds.

- **Read-only swarm, keyed writes.** Anonymous peers can only read. A push publishes through the
  daemon that holds the repository's signing key (`got push`, or `git push` to a `got::` remote) —
  the same torrents, the same signatures, no server, no forge.
- **Public by design.** Torrents carry no access control and expose peer addresses. Publish
  public repositories only.
- **No server in the path.** No index, account, official seeder, or tracker is required. Public
  trackers are on by default, refreshed daily with cached and embedded fallbacks; use `--tracker`
  or `--tracker-list` for a specific set, and `--no-tracker` to opt out without disabling DHT.

Project site: <https://pijalu.github.io/gittorent/>

## Thirty seconds, real output

Every console block in this README is copied from a real run of the commands shown, not written by
hand. (There used to be a screenshot of the quick start here; a picture of a terminal goes stale
the moment the output changes and nothing can check it, so the transcripts are the only artifact of
record.)

A repository is published from the source machine (this is an actual run, trimmed to the lines
that matter):

```console
$ got init --repo /tmp/got-v1-quickstart.RVIGZo/demo --user "You <you@example.com>"
repository got13pslwvl7b7f4ytzm5iuac7fhoztzy7ueo6cjijrmrnpjjeartdtrlvcorymxobeysbijdghbyddneier2siys55nsl45w4qsk6oa4y54znq6pvzyhcskk2qrvfxlgder
key /private/tmp/got-v1-quickstart.RVIGZo/demo/.git/got/keys/repository.mldsa87.pem

$ got add --repo /tmp/got-v1-quickstart.RVIGZo/demo README.md
$ got commit --repo /tmp/got-v1-quickstart.RVIGZo/demo -m "first commit"
453012a9344c12585401c9245b2717f2fae1ccf9

$ got publish --repo /tmp/got-v1-quickstart.RVIGZo/demo --pointer /tmp/got-v1-quickstart.RVIGZo/pointer.json --listen 127.0.0.1:0 --offline --no-tracker
share gotp1:Advku1V_D8vMTyzqKAF8p3ZnnH6Ed4SUJiyLXpSQEZjnFdROjhl3BJiQUJGY4cDG0iCR1JGJd62S-dtyElecDmO8y2Hn1zg4pKVqEaluswyRAS0wnzpepU0Bn4P9zlImcjrcIC1AAQR_AAABzzg
repository got13pslwvl7b7f4ytzm5iuac7fhoztzy7ueo6cjijrmrnpjjeartdtrlvcorymxobeysbijdghbyddneier2siys55nsl45w4qsk6oa4y54znq6pvzyhcskk2qrvfxlgder
sequence 1
chunks 1 (new 1, already staged 0)
infohash 2d309f3a5ea54d019f83fdce5226723adc202d40
pointer /tmp/got-v1-quickstart.RVIGZo/pointer.json
seeders [127.0.0.1:53048]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
```

The magnet and per-tracker lines are trimmed from this quick start; [the tracker guide](docs/seeding.md#trackers)
shows complete current output. The statistics line below was refreshed from an isolated default-tracker run
with a loopback tracker, so the documentation run did not contact public services.

`got publish` stays in the foreground on purpose: that process **is** the swarm, so keep it
running while others clone. When you do press ctrl-c, the seed does not die with it: the `got`
daemon — started automatically, once per user, the first time a command needs one — takes over the
publication and keeps announcing and serving. Ask it, and stop it when you no longer want to seed:

```console
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 2, peers 0, announces 2, tracker_announcing 2
$ got daemon stop
daemon stopped
```

That `share` line is the whole address of the repository — 153 characters in this run, with the
repository identity, the exact publication and a peer to ask, so it survives a chat message unedited:

```console
$ got clone gotp1:Advku1V_D8vMTyzqKAF8p3ZnnH6Ed4SUJiyLXpSQEZjnFdROjhl3BJiQUJGY4cDG0iCR1JGJd62S-dtyElecDmO8y2Hn1zg4pKVqEaluswyRAS0wnzpepU0Bn4P9zlImcjrcIC1AAQR_AAABzzg /tmp/got-v1-quickstart.RVIGZo/literal-copy
Cloning into '/tmp/got-v1-quickstart.RVIGZo/literal-copy'...
remote origin got::follow:gotp1:Advku1V_D8vMTyzqKAF8p3ZnnH6Ed4SUJiyLXpSQEZjnFdROjhl3BJiQUJGY4cDG0iCR1JGJd62S-dtyElecDmO8y2Hn1zg4pKVqEaluswyRAS0wnzpepU0Bn4P9zlImcjrcIC1AAQR_AAABzzg
$ git -C /tmp/got-v1-quickstart.RVIGZo/literal-copy log --oneline
453012a first commit
```

A pointer file, a magnet link, a `.torrent` file and the bare repository name all work the same
way when they can travel (same machine, CI, a shared disk, a chat attachment).

A link pins **one publication**, which is what makes sharing it reproducible — the clone is exactly
the state that was shared. Got records that pin with a `follow:` marker in `origin`, so the *next*
`got pull` (or `git pull`) asks for the repository's newest publication and falls back to the pin
when nobody answers. Nothing extra to type, and nothing lost when you are offline.

```console
$ got clone --pointer /tmp/got-share/pointer.json copy
Cloning into 'copy'...
$ cd copy && git log --oneline
0a18d19 first commit
```

Publishing again moves the repository forward; consumers just update:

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

Every clone and every pull prints what it verified, including whether a locator was answered
locally instead of by the publisher:

```console
$ got resolve --pointer /tmp/got-v1-quickstart.RVIGZo/pointer.json --offline
repository got13pslwvl7b7f4ytzm5iuac7fhoztzy7ueo6cjijrmrnpjjeartdtrlvcorymxobeysbijdghbyddneier2siys55nsl45w4qsk6oa4y54znq6pvzyhcskk2qrvfxlgder
sequence 2
digest ab40121f7e9c22ef6ab2810cae2afe75a4f14f86ff2e92cba26652de3ca52b69
head refs/heads/main 453012a9344c12585401c9245b2717f2fae1ccf9
cached false
ref refs/heads/main 453012a9344c12585401c9245b2717f2fae1ccf9
artifact a3f7342a9704149fbad96517d01e5db7be5a3253 e7294221aa08adcc2992d2257caba9b2857450c6c39615ed3ea850ec606adbb7 211 bytes
```

## Five things worth knowing

1. **A key commitment is the identity.** `got init` creates an ML-DSA-87 authentication key and a
   separate Ed25519 BEP-44 discovery key (one 132-character `got1…` name per repository). Lose the
   key pair and consumers treat the project as a different repository; never commit it. Snapshot
   format 1 always requires ML-DSA-87; there is no legacy repository-authentication mode.
2. **Content, not copies.** A publication is split into Git pack **chunks** named after the
   SHA-256 of their bytes, so identical objects are always the same torrent. A fork republishes
   only the chunks it added, and a peer holding only the upstream's chunks helps its clone.
3. **Freshness is a number.** Each publication signs a snapshot with a `sequence`. Rollback and
   equal-sequence conflicts are refused — timestamps never decide anything.
4. **Five ways to share, and one of them fits in a chat message.** A packed link (`gotp1:…`,
   ~160 characters) carries the repository identity, the publication and a peer; a pointer file
   (a path), a magnet link (self-contained address of the signed snapshot) and a `.torrent` file
   (the conventional BitTorrent document, with your addresses in it) all work too, and a
   repository name is resolved through the DHT. All of them are hints: the signature decides what
   is accepted.
5. **Git is optional.** `got` is an all-in-one client: `init`, `add`, `commit`, `log`, `diff`,
   `branch`, `merge`, `rebase`, `tag`, `publish`, `clone`, `pull`, `daemon` work with **no `git`
   binary on `PATH`**. When git is installed, `got` uses it as the authoritative engine. The one
   flow that needs git on both ends is a push: `got push` drives canonical `git push` on the
   client, and the receiving daemon runs git's receive-pack.

## Install

Requires **Go ≥ 1.27** (for ML-DSA-87 signing and TLS) and **macOS 13+** on Apple platforms
(and **git ≥ 2.40** for the test suite and for `git clone got://…`; the `got` binary itself needs
no git).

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
| start a repository (and its signing key pair) | `got init --user "You <you@example.com>"` |
| work as usual | `got add .` · `got commit -m "msg"` · `got status` · `got log --oneline` · `got diff` |
| branch, merge, tag, remotes | `got branch topic` · `got checkout topic` · `got merge topic` · `got tag -m "release" v1` · `got remote add origin URL` |
| publish a snapshot and seed it | `got publish --pointer pointer.json` |
| hand the publication over as a file | `got publish --pointer pointer.json --torrent repo.torrent` |
| re-seed every recorded publication | `got serve --pointer pointer.json` |
| serve everything this cache holds | `got seed` |
| keep seeding after ctrl-c | the daemon does it — check with `got daemon status` · `got daemon statistics`, stop with `got daemon stop`, run one explicitly with `got daemon start` |
| push a commit into the swarm | `got push origin main` (drives `git push`; the publisher's daemon holds the key) |
| share it with someone | send them the `share gotp1:…` line `got publish` prints |
| clone from a link, a pointer, a torrent file or a name | `got clone gotp1:… dir` · `got clone --pointer p.json dir` · `got clone 'magnet:?xt=…' dir` · `got clone --torrent repo.torrent dir` · `got clone --id got1… dir` |
| update a clone | `got pull` (in the clone; add `--merge` when it diverged, or `got rebase`) · `git pull` when git is installed |
| check what a locator would give you | `got resolve --pointer p.json` · `got resolve --packed gotp1:…` · `got resolve --torrent repo.torrent` |
| see what the cache holds, and bound it | `got cache info` · `got cache prune --keep 2` (add `--dry-run` first) |
| read the manual | `got help`, `got help commit` |

Notes that save an afternoon: flags are Go-style, so it is `got commit -a -m "msg"`, never
`-am`; `got merge` fast-forwards when it can, otherwise it makes a merge commit (whole files only
— a path changed on both sides is refused); there is no `reset`, `stash` or
`cherry-pick`; and running any command from a subdirectory applies it to the
repository that contains it, as git does.

## Where to go next

The README stops at "it works, here is how to drive it". Everything else has its own document:

| You want to… | Read |
| --- | --- |
| understand how it works before trusting it | [`docs/concepts.md`](docs/concepts.md) — snapshots, chunks, cache layout, verification order, security model |
| publish, re-seed, share and troubleshoot | [`docs/seeding.md`](docs/seeding.md) — the publisher guide, every command and error |
| keep a seed alive after you close the terminal | [`docs/seeding.md`](docs/seeding.md) — the daemon, its registry and jobs, remote daemons, authenticated push (design in [`docs/plan/daemon.md`](docs/plan/daemon.md)) |
| use the protocol with plain `git` | [`docs/git.md`](docs/git.md) — `git-remote-got`, `got::` URLs, `git clone/fetch/pull`, pushing through the daemon, env vars |
| know why there is no server and what that costs | [`docs/decentralization.md`](docs/decentralization.md) — identity, discovery, threat model, offline behaviour |
| run it on macOS, Linux or Windows | [`docs/platforms.md`](docs/platforms.md) — per-target test status and platform-specific code |
| judge whether it is ready for work you depend on | [`docs/production-readiness.md`](docs/production-readiness.md) — the observed gaps, ranked, each with an issue |
| drive `got` from an AI agent | [`skills/got/SKILL.md`](skills/got/SKILL.md) — a ready-made agent skill |
| change the code | [`AGENTS.md`](AGENTS.md) + [`docs/plan.md`](docs/plan.md) — ground rules and normative decisions |
| check the dependency licenses | [`docs/licensing.md`](docs/licensing.md) — audit of every compiled module |

## Status and limits

Early (`v0.1.2`) but honest: the whole vertical slice is implemented and tested end to end
against real `git`. These limits are deliberate scope, not bugs:

- **Read-only swarm; writes are keyed, not anonymous.** Peers without the signing key can only
  read. `got push`/`git push` into a `got::` remote publishes the next sequence through the daemon
  that holds the key (canonical git required on both ends); with no daemon, it refuses with an
  explicit error.
- **SHA-1 repositories only.** SHA-256 repositories are refused at init and at publish.
- **Networking works, and the proof has widened.** `got` listens on every interface by default,
  advertises a routable address (a bound host, the host's outbound address, or the router's
  external address over UPnP) and discovers peers through the DHT. Four things are now measured
  rather than asserted: a clone that crosses a real NAT through a forwarded port (`make e2e-nat`),
  a publisher behind a NAT becoming reachable through its own UPnP mapping with the consumer
  holding nothing but a share string (same target), a mainstream third-party BitTorrent client
  fetching a publication byte for byte (`make e2e-interop`), and three seeders serving two dozen
  concurrent consumers without exceeding their peer cap. What is still **not proven**: real
  internet scale, carrier-grade or symmetric NATs, and clients that speak only magnet/DHT. See
  [`docs/platforms.md`](docs/platforms.md) for the transcripts and the exact boundary.
- **Nothing is private.** Publishing exposes peer addresses; there is no access control.
- **Refused loudly, never half-published:** shallow or partial repositories, alternates, symlinks
  inside artifacts, LFS payloads, oversized metainfo.

[`docs/production-readiness.md`](docs/production-readiness.md) lists the gaps that stand between this
and software you rely on for work — cache growth, no resource limits on a seeder, the cost of an
update — each ranked and tracked as an issue.

## Platform support

`got` and `git-remote-got` build and run on **macOS 13+, Linux and Windows** (amd64 + arm64); `make
check` cross-compiles all six targets and the Windows job runs natively in CI. Details, including
the two behaviours behind build tags and the per-target test matrix:
[`docs/platforms.md`](docs/platforms.md).

## Contributing

Read [`AGENTS.md`](AGENTS.md) first, then:

```sh
make tools    # pinned lint toolchain
make check    # vet + lint + license gate + unit tests + cross-build
make e2e      # clone/fetch/pull against real git over torrent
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
