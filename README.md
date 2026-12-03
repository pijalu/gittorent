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

## Publisher quickstart

New here? The [complete beginner guide](docs/quickstart.md) expands every step and its failure
remedies. The console excerpts below come from [one real publisher/consumer run](docs/quickstart-transcript.md);
`sh` blocks are procedures to adapt, not fabricated output.

Publish public content only. Install both binaries ([install](#install)), then initialise a signing
identity and make a commit with `got` alone:

```sh
got init --repo demo --user "Your Name <you@example.com>"
printf '# My public project\n' > demo/README.md
got add --repo demo README.md
got commit --repo demo -m "first commit"
got publish --repo demo --pointer "$PWD/pointer.json"
```

Keep `got publish` running while the first consumer clones. It seeds in the foreground; Ctrl-C hands
the publication to the automatically started daemon. The real loopback publication (magnet line
omitted) printed:

```console
$ got publish --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --listen 127.0.0.1:0 --offline --no-tracker
share gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 1
chunks 1 (new 1, already staged 0)
infohash 845b60b597b16614ec24e5e86996ed2383d4fd80
pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json
seeders [127.0.0.1:57044]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
```

**What to share:** send the entire current `share gotp1:…` line, including the word `share`, without
wrapping or truncating it. The consumer copies the `gotp1:` token—not the `share` label—into
`got clone`. The token pins one publication; the recorded `follow:` origin finds later ones. Never
share `.git/got/keys/`, the ML-DSA-87 private key, or daemon credentials. A pointer file contains
machine-local paths, so do not use it as an off-host share mechanism.

Monitor in a second terminal. A running daemon with a swarm listener and a nonzero torrent count is
the basic healthy state; `no jobs` is healthy, and verified upload bytes increase when peers fetch:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got daemon repo list
got daemon repo show got1…
got resolve --packed 'gotp1:…'
```

If seeding stopped, `got serve --repo demo --pointer "$PWD/pointer.json"` re-seeds the recorded
publications and prints a fresh share line. `got daemon stop` deliberately stops daemon seeding.
For an ordinary update, commit and run `got publish` again. Existing consumers use `got pull`; send a
fresh share line to new consumers after re-seeding.

An authenticated push is the exceptional update path: it needs Git 2.40+ on both ends and the
writable publisher daemon that holds the repository key. Set the pointer remote once, then commit
and push from another publisher checkout:

```sh
got clone --pointer "$PWD/pointer.json" publisher-checkout
git -C publisher-checkout remote set-url origin "got::$PWD/pointer.json"
git -C publisher-checkout config user.name "Your Name"
git -C publisher-checkout config user.email "you@example.com"
printf 'published through got push\n' > publisher-checkout/pushed.txt
got add --repo publisher-checkout pushed.txt
got commit --repo publisher-checkout -m "pushed commit"
(cd publisher-checkout && got push origin main)
got resolve --pointer "$PWD/pointer.json"
```

A consumer without that key gets a read-only refusal; `got init` in a consumer creates a separate
fork identity, not write permission.

## Consumer quickstart

Receive the complete `share gotp1:…` line from the publisher. Copy its unchanged `gotp1:` token into
the clone command and choose a new directory:

```sh
got clone 'gotp1:…' consumer
cd consumer
got remote
got pull
```

The real clone used only that locator plus loopback-only discovery flags:

```console
$ got clone --offline --no-tracker gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ /tmp/got-v1-quickstart-final.yAEH4r/consumer
Cloning into '/tmp/got-v1-quickstart-final.yAEH4r/consumer'...
remote origin got::follow:gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -1
c741cfa first commit
```

The first checkout is exactly the pinned publication. `follow:` makes `got pull` ask for the newest
one and fall back to the pin if discovery is unavailable. A real update fast-forwarded as follows
(the explicit pointer and peer keep the recording on loopback):

```console
$ got pull --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
from c741cfa
to c2e719c
ref refs/heads/main
fast-forward c741cfa..c2e719c
```

To rebase your own changes after the publisher moves, set a local identity, commit, then pull and
rebase. The pull records the new tip before refusing divergence; no local commit is lost:

```sh
git config user.name "Your Name"
git config user.email "you@example.com"
printf 'my local note\n' > local-note.txt
got add local-note.txt
got commit -m "consumer note"
got pull       # if this reports divergence:
got rebase
got log --oneline -3
```

The real remedy replayed one local commit onto the newer publisher history:

```console
$ got rebase --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer
rebased 1 commit(s) onto 7309560
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -3
7309560 consumer note
f656bc4 second pushed commit
c2e719c pushed commit
```

Use `got pull --merge` instead if you want a merge commit. Rebase creates new local commit IDs and
does not grant publish permission.

Your daemon retains and seeds verified content after clone/pull. Monitor torrent, job, cache, and
byte activity with the same commands on the consumer:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
got resolve --packed 'gotp1:…'
got seed       # optional foreground seed of everything in this cache; Ctrl-C hands it to the daemon
```

`cached true` from `resolve` means a verified local copy answered, not that a remote seeder is
online. `peers 0` is normal while idle. If a locator cannot find bytes, ask the publisher to run
`got serve` and send a fresh line; for direct tests, pass its printed seeder as `--peer HOST:PORT`.
If discovery is disabled, enable it or use a locator with a live peer. See
[all consumer failure remedies](docs/quickstart.md#5-if-something-does-not-work).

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
make check    # vet + lint + license + unit tests + cross-build + site validation
make e2e      # clone/fetch/pull against real git over torrent
make site     # render every document and crawl the local GitHub Pages artifact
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
