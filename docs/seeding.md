# Publishing and seeding a repository

This guide is for the person who **publishes** a Git repository and keeps it available:
it covers the one-time key setup, the publish/update/re-seed loop, what `got` writes into
your `.git` directory, what you can and cannot share today, and every error you are likely
to hit. For cloning on the consumer side see [`../README.md`](../README.md);
for the normative protocol decisions see [`plan.md`](plan.md).

Every command below was run against a real repository and its output is pasted verbatim from
that run (git 2.56.1, go1.27.4, macOS arm64). The demo repository was created at
`/tmp/got-g6/demo` with pointers under `/tmp/got-g6/`; substitute your own
paths. Commands appear exactly as executed, so `/tmp/...` paths show up in both command and
output.

---

## 1. What a publication is

One publication produces five things, in this order:

| Object | Mutable? | What it is |
| --- | --- | --- |
| **chunks** | no | Self-contained Git packs holding the objects reachable from `refs/heads/*` + `refs/tags/*`, one file per chunk, named `chunk-<sha256 of its bytes>.pack`. |
| **chunk torrents** | no | One v1 metainfo per chunk. The name is the content address, so any repository holding that chunk derives the same info-hash. |
| **snapshot** | no | Signed JSON: repository ID, sequence, refs map, and one entry per chunk with info-hash + sha256 + size. |
| **snapshot torrent** | no | v1 metainfo for the snapshot **file itself**, named `<repositoryID>.<sequence>.snapshot.json`. Its info-hash is what a magnet link carries. |
| **pointer** | **yes** | Names the newest snapshot plus the peers currently seeding it. |

Freshness is the snapshot **sequence**, never a timestamp. Every publish that finds a new
commit produces sequence *n+1* and rewrites the pointer last — after the chunks are staged,
verified and seeding. Chunks that did not change keep their content address, so their torrents
are reused as-is; only the chunks holding new objects are new torrents. That is why a fork can
seed the packs it shares with its upstream (see [Forking](#6a-forking-a-fork-seeds-its-upstreams-packs)). Seeding is what makes the bytes reachable: `got
publish` and `got serve` stay in the foreground until you press ctrl-c, and the seeding daemon
([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)) takes the seed over from there, so
closing the terminal does not take the repository offline.

---

## 2. Before you start

```sh
go version && git --version
```

```
go version go1.27.4 darwin/arm64
git version 2.56.1
```

`got` requires Go ≥ 1.27 (`go.mod`); git ≥ 2.40 (`internal/gitx.MinVersion`) is only needed for
plain-git interop (`git clone got://…`) and for pushes ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)).
Install both binaries — `got` also needs `git-remote-got` next to it (or on `PATH`):

```sh
make build    # ./bin/got and ./bin/git-remote-got, version stamped from git describe
make install  # into $(go env GOBIN), else $(go env GOPATH)/bin
```

Real output of `make install` and the resulting version. The stamp is `git describe` of the built
commit, so a tagged build reports just the tag and a working copy adds its distance from it:

```
go install -ldflags "-X github.com/pijalu/gittorent/internal/version.stamped=v0.1.2-137-g9b3762f" ./cmd/got ./cmd/git-remote-got
```

```console
$ got version
got v0.1.2-137-g9b3762f
```

Without a checkout:

```sh
GOBIN=/tmp/gobin-test go install github.com/pijalu/gittorent/cmd/got@latest
```

```
go: downloading github.com/pijalu/gittorent v0.1.2
got v0.1.2
```

### The limit that matters before you plan a deployment

**A publication is reachable as far as its announced address is reachable.** `got` listens on every
interface and tells the swarm its dialable address; it asks the router to map the port over
UPnP/NAT-PMP, and the DHT announces what the network sees. When that address is not reachable from
where the consumer is, the publication is not either
([`platforms.md`](platforms.md) §"Asking the router for a port" shows the mapping being installed by
a gateway and the consumer cloning with nothing but a share string) — a host on the same LAN, for
example, usually cannot dial the publisher's own external address:

```sh
# If the discovered address is unreachable from this network, supply one that works:
got pull --id <got2-repository-id> --peer 192.168.0.137:58594
```

Peer hints are validated but no longer refused for being non-loopback: an address another machine
can dial is accepted, including a DNS name. What is proven: a clone crossing a real NAT through a
forwarded port, and a publisher behind a NAT becoming reachable through its own UPnP mapping, both
in [`platforms.md`](platforms.md) (`make e2e-nat`). What is not: carrier-grade or symmetric NATs and
peer-to-peer traversal across hostile networks. A mainstream third-party client fetches a
publication byte for byte when given torrents and a tracker (`make e2e-interop`); magnet/DHT-only
clients in a public swarm are untested. Everything a
consumer accepts is verified regardless of who served it, so an unreachable peer costs time, never
integrity.

---

## 3. One-time: create the repository identity

```console
$ got init --repo /tmp/got-pq-quickstart.CP0X4y/demo --user "You <you@example.com>"
repository got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
key /private/tmp/got-pq-quickstart.CP0X4y/demo/.git/got/keys/repository.mldsa87.pem
```

The got2 repository ID is `got2` + lowercase base32 (no padding) of the 32-byte Ed25519 BEP-44
discovery public key followed by SHA-384 of the ML-DSA-87 authentication public key. It is 132
characters long. Every v2 snapshot carries the ML-DSA-87 public key and the consumer binds it to
that commitment. The Ed25519 key signs discovery records only; it cannot authenticate content.

The PKCS#8 key pair is `.git/got/keys/repository.mldsa87.pem` (mode `0600`). **If you lose it, the
project is a different repository** and existing consumers will refuse new snapshots. Back it up
like any other signing key; never commit it.

An existing got1 repository is never rotated by ordinary `got init`. Run `got init --post-quantum`
to retain its discovery key, add an ML-DSA-87 key and continue the publication sequence under a
new got2 ID. The legacy `repository.ed25519` file stays in place for recovery; share the new ID.
While migrating consumers, legacy v1 fetching requires explicit `GOT_ALLOW_LEGACY_ED25519=1`.
New publications always use snapshot v2/ML-DSA-87 and never consult that override.

`got init` is idempotent-safe. Publishing without a key fails instead of minting one silently:

```sh
got publish --repo <repository-without-got-init> --pointer /tmp/nokey.json
```

The error names both `keys/repository.mldsa87.pem` and the legacy recovery path; no key is created
as a side effect of publishing.

---

## 4. First publication

```console
$ got publish --repo /tmp/got-pq-quickstart.CP0X4y/demo --pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json --listen 127.0.0.1:0 --no-tracker --no-announce
share gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA
repository got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
sequence 1
chunks 1 (new 1, already staged 0)
infohash a6037a324c9d0220312369ee6e0f0810f0963eec
pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json
seeders [127.0.0.1:59632]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
```

The magnet line is omitted here; §8 shows the locator forms.

Reading it:

- `sequence 1` — first publication of this repository. Consumers reject anything that does not
  move the sequence forward.
- `chunks 1 (new 1, already staged 0)` — how many chunk torrents this publication serves, and how
  many of those were already in `.git/got/data` from an earlier publish. The second number is
  what makes republishing cheap; it is always 0 on a repository's first publish.
- `infohash` — the torrent info-hash of the **snapshot document**, i.e. the magnet's `xt`.
  Immutable; sequence 2 gets a new one. The per-chunk info-hashes are listed by
  `got resolve --pointer <pointer>`.
- `magnet` — a link that carries everything a consumer needs: the snapshot torrent's own
  info-hash (`xt`), the file name (`dn`), its length (`xl`), and this process's address
  (`x.pe`). The hint is optional: a link carrying only `xt` resolves through DHT discovery
  wherever `GOT_DHT=on`, which is how the link keeps working when this address changes —
  as long as some swarm member serves the bytes. See [Sharing what you
  published](#8-sharing-what-you-published) for the whole locator menu.
- `pointer` — where the mutable pointer was written. Omit `--pointer` to use
  `<git-dir>/got/pointer.json`.
- `seeders` — the address(es) this process is seeding on. Recorded in the pointer so consumers
  know who to dial.
- `serving; press ctrl-c to stop` — the process is the swarm while it runs. When it exits, the
  seeding daemon ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)) that `got init`
  auto-started keeps the publication seeded and announced; `got serve`
  ([§7](#7-re-seeding-after-a-restart)) revives a publication explicitly.

Flags:

```sh
got help            # every command, in one page
got help publish    # one command: synopsis, the notes that matter, every flag
```

```
got - Git Over Torrent

Usage:
  got init    [--repo PATH] [--branch NAME] [--bare] create a repository here if needed
              [--user "Name <email>"] [--post-quantum]  and its ML-DSA-87 signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR] [--torrent PATH] [--bootstrap NODES] [--no-announce] [--offline]
  got serve   [--repo PATH] [--pointer PATH]      re-seed every recorded publication
              [--listen ADDR] [--torrent PATH] [--bootstrap NODES] [--no-announce] [--offline]
  got seed    [--cache DIR]                       serve and announce everything
              [--listen ADDR] [--bootstrap NODES] [--no-announce] [--offline]
                                                  the cache holds (you become a peer)
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got resolve --magnet URI [--id REPOSITORY]      same, resolving a magnet link
  got resolve --packed gotp2:…                    same, from a short shareable link
  got resolve --torrent FILE.torrent              same, from a .torrent file
  got resolve --id got2…                          same, resolving a repository name only
  got resolve … [--peer ADDRS]                    dial explicit peers instead of discovering
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
  got clone   --magnet URI [--] DIRECTORY         same, from a magnet link
  got clone   gotp2:… DIRECTORY                   same, from a short link (paste-friendly)
  got clone   --torrent FILE.torrent DIRECTORY    same, from a .torrent file
  got clone   --id got2… [--] DIRECTORY           same, from the name alone (DHT)
  got clone   got2… DIRECTORY                     same, with the name as the first argument
  got pull    [--repo PATH]                       update a clone to the newest snapshot
  got pull    [--pointer PATH | --magnet URI | --packed gotp2:… | --torrent FILE | --id got2…]
                                                  update from an explicit locator
  got pull    --follow                            follow the newest publication of the origin
  got push    [ARGS…]                             git push through the got remote helper
  got cache   info | prune [--keep N] [--dry-run] inspect the cache, drop unreferenced packs
  got daemon  start [--foreground]                 seed everything got knows
              stop | status [--json] | statistics [--json]
              repo add/list/show/remove/rescan     manage what the daemon seeds
              jobs list/show/cancel/watch          follow the daemon's work
  got version                                     print the build version

Daemon policy flags (--daemon, --no-daemon, --daemon-endpoint,
--daemon-state-dir) apply to init, clone, pull, publish, serve, and seed:
--no-daemon runs the command directly, without starting or contacting a daemon.

Local Git commands (in-process through go-git, no git binary needed):
  got add      [--repo PATH] [--] PATH...         stage changes (all of them by default)
  got status   [--repo PATH]                      report what differs from HEAD
  got commit   -m MESSAGE [--repo PATH] [-a]      record the staged tree
               [--amend] [--allow-empty] [--author "N <E>"]
  got log      [--repo PATH] [-n N] [--oneline]   print history, newest first
  got diff     [--repo PATH] [--cached] [FROM TO] unstaged by default, staged with
                                                  --cached, or between two revisions
  got show     [--repo PATH] [REV]                print one commit and its patch
  got branch   [--repo PATH] [-d] [NAME]          list, create or delete a branch
  got checkout [--repo PATH] [-b|-c] [-f] NAME    switch the worktree and HEAD
  got switch   [--repo PATH] [-c] [-f] NAME       same, spelled the newer way
  got tag      [--repo PATH] [-m MESSAGE] [NAME]  list, create or delete a tag
  got merge    [--repo PATH] REF                  merge a ref: fast-forward when possible,
                [--merge]                           else a three-way merge commit; conflicts
                                                    and unrelated histories are refused
  got rebase   [--repo PATH] [UPSTREAM]           replay this branch onto UPSTREAM
                (default refs/remotes/origin/<branch>, recorded by got pull)
  got remote   [--repo PATH] [add NAME URL]       list, add or remove a remote
               [--repo PATH] [remove NAME]

Help:
  got help                this text
  got help COMMAND        what one command does, its flags and its arguments
  got COMMAND --help      the same, without the help subcommand

A normal Git workflow needs nothing but this binary:
  got init --user "You <you@example.com>"
  got add . && got commit -m "first commit"
  got branch topic && got checkout topic && got log --oneline && got diff
  got tag -m "release" v1 && got publish --pointer /tmp/pointer.json --torrent /tmp/repo.torrent
  got clone --pointer /tmp/pointer.json ./copy        # or the printed magnet / gotp2… link
  got clone --torrent /tmp/repo.torrent ./other-copy  # or the .torrent file itself
  got pull                                            # in the clone; --merge if it diverged
  got rebase                                          # replay your commits onto the snapshot
```

Defaults: `--repo .`, `--pointer <git-dir>/got/pointer.json`, `--listen 127.0.0.1:0` (random
loopback port).

---

## 4a. Serving a repository that already exists

Everything so far started from a repository `got` created. `got init` fits an existing checkout
just as well — a project whose history was made entirely with plain `git`. Nothing in the
repository is rewritten: `got` reads `refs/heads/*` and `refs/tags/*` as they are, packs them into
chunks at publish time, and writes only under `.git/got/`.

The transcripts in this section come from a second run, with a repository at
`/tmp/got-docs/notes`; substitute your own paths.
The repository is created with git alone:

```sh
git init -q -b main /tmp/got-docs/notes
cd /tmp/got-docs/notes
git config user.name "Ada Lovelace"; git config user.email "ada@example.com"
printf '# Notes\n\nScratch notes served over BitTorrent.\n' > README.md
git add README.md && git commit -q -m "Initial notes"
printf 'Design decisions\n================\n\n- chunks are content-addressed\n' > DESIGN.md
git add DESIGN.md && git commit -q -m "Record the first design decision"
```

Hand the checkout to `got`. `--user` records the identity `got commit` puts on commits made from
now on; the existing history keeps its authors:

```sh
got init --user "Ada Lovelace <ada@example.com>"
```

```
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
key /private/tmp/got-docs/notes/.git/got/keys/repository.mldsa87.pem
```

And publish exactly as in [§4](#4-first-publication):

```sh
got publish --pointer /tmp/got-docs/notes.pointer --listen 127.0.0.1:0 --no-tracker --no-announce
```

```
share gotp2:AsDGvvIoZa09UzYas2OHIROjfLkqJm4tesb6Qw89bQz7HdEOsMzTiOcs5RdyUNSSfoG6-9bJE7NzcZjiDB20pfIC5ZJTtiSwnX8OpvvMT8muAaIPxgJenNa-MnXE8wpXjRbQ_MtRAQR_AAAB8es
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
sequence 1
chunks 1 (new 1, already staged 0)
infohash a20fc6025e9cd6be3275c4f30a578d16d0fccb51
magnet magnet:?xt=urn:btih:a20fc6025e9cd6be3275c4f30a578d16d0fccb51&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.1.snapshot.json&xl=10436&x.pe=127.0.0.1:61931
pointer /tmp/got-docs/notes.pointer
seeders [127.0.0.1:61931]
serving; press ctrl-c to stop
```

A git-made history is published like any other: one chunk, sequence 1, and consumers can clone
from the `share` line alone ([§6b](#6b-updating-a-clone-fast-forwards-merges-rebases)). From here
on the publisher needs no git binary either.

### The next update needs no git

The commit that moves the repository to sequence 2 can be made with `got` alone:

```console
$ printf 'Design decisions\n================\n\n- chunks are content-addressed\n- snapshots are signed\n' > DESIGN.md
$ got status
 M DESIGN.md
$ got add DESIGN.md
$ got commit -m "Sign the snapshots too"
a03ed435e364c6951cdd047cd3e59a712a26f8d0
$ got publish --pointer /tmp/got-docs/notes.pointer --listen 127.0.0.1:0 --no-tracker --no-announce
share gotp2:AsDGvvIoZa09UzYas2OHIROjfLkqJm4tesb6Qw89bQz7HdEOsMzTiOcs5RdyUNSSfoG6-9bJE7NzcZjiDB20pfIC5ZJTtiSwnX8OpvvMT8muAn55nntmQm_BYpANO49kh2E6_HeiAQR_AAAB8fg
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
sequence 2
chunks 1 (new 1, already staged 0)
infohash 7e799e7b66426fc162900d3b8f6487613afc77a2
magnet magnet:?xt=urn:btih:7e799e7b66426fc162900d3b8f6487613afc77a2&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.2.snapshot.json&xl=10498&x.pe=127.0.0.1:61944
pointer /tmp/got-docs/notes.pointer
seeders [127.0.0.1:61944]
serving; press ctrl-c to stop
```

Sequence 2, one new chunk: the chunk holding the new commit is the unit a consumer downloads, and
the previous chunk kept its content address ([§6](#6-publishing-an-update)).

---

## 5. What `got` wrote into your `.git`

Nothing outside `.git/got/` is touched — the live `.git` directory is never published. After
one publication of a one-chunk repository, `find .git/got -maxdepth 2 -print | sort` printed:

```
.git/got
.git/got/data
.git/got/data/chunk-e0ab9e3619b873d25298972126acd9ff68346e23a6a4817e258d3b53dbc58f2e.pack
.git/got/data/chunk-e0ab9e3619b873d25298972126acd9ff68346e23a6a4817e258d3b53dbc58f2e.pack.torrent
.git/got/data/got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.1.snapshot.json
.git/got/data/got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.1.snapshot.json.torrent
.git/got/keys
.git/got/keys/repository.mldsa87.pem
.git/got/scratch
.git/got/snapshots
.git/got/snapshots/1.json
.git/got/state.json
```

- `keys/` — the PKCS#8 ML-DSA-87 authentication and Ed25519 discovery key pair (mode 0600).
  Back it up; never commit it.
- `snapshots/<sequence>.json` — the signed snapshot of each publication. Immutable, kept for audit.
- `data/` — the seeding data directory: every chunk file, the snapshot document, and each one's
  `.torrent` metainfo next to it. This is the only directory a seeder serves.
- `state.json` — the publisher's highest published sequence, the chunk list and digests. Do not
  hand-edit.

After the update in [§6](#6-publishing-an-update) the directory also holds
`publications/1.json`: the superseded sequence-1 record, archived by sequence so
[§7](#7-re-seeding-after-a-restart) can bring every recorded publication back after a restart.
`state.json` itself always describes the newest sequence.

Chunk file names are content addresses, so `data/` never holds two copies of the same bytes:
republishing an unchanged repository rewrites nothing, and a re-published fork keeps its
upstream's chunk files untouched. `data/` therefore grows with the repository's *distinct*
chunks, not with the number of publications. Nothing here is published as a directory: each
`.pack` and each snapshot document becomes its own single-file torrent.

The plan/build/verify workspace lives in `scratch/<sequence>/` and is deleted as soon as the
publication is recorded.

---

## 6. Publishing an update

Commit as usual — with git, or with `got add`/`got commit` alone
([§4a](#4a-serving-a-repository-that-already-exists) shows a full update made without git) — then
publish again with the same pointer path:

```sh
cd /tmp/got-pq-quickstart.CP0X4y/demo
got publish --repo . --pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json --listen 127.0.0.1:0 --no-tracker --no-announce
```

```
share gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAvMmldPeIVrBBgdZTk0JcgnL8nWUAQR_AAAB6VI
repository got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
sequence 2
chunks 1 (new 1, already staged 0)
infohash f32695d3de215ac10607594e4d097209cbf27594
magnet magnet:?xt=urn:btih:f32695d3de215ac10607594e4d097209cbf27594&dn=got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7.2.snapshot.json&xl=10498&x.pe=127.0.0.1:59730
pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json
seeders [127.0.0.1:59730]
serving; press ctrl-c to stop
```

Same repository ID, sequence +1, a **new magnet link** (a snapshot torrent is immutable, so
sequence 2 is a different link from sequence 1) — and one rebuilt chunk containing the new history.
In a multi-chunk repository, unchanged chunks keep their content addresses, files, torrents and
info-hashes. Consumers that already have sequence 1 fast-forward; see
[Verifying your own publication](#9-verifying-your-own-publication). The pointer is rewritten only after the chunks are staged, verified and seeding, so an
interrupted publish leaves the previous pointer intact. The superseded sequence-1 record is
not thrown away either: it moves into `publications/1.json` under `.git/got`, where
[§7](#7-re-seeding-after-a-restart)'s re-seed finds it.

---

## 6a. Forking: a fork seeds its upstream's packs

A fork is a normal repository with its own key — and it publishes only what it added. Take the
demo repository, clone it, add commits, and publish from the clone:

```sh
cd /tmp/got-g6
git clone -q demo fork && cd fork && …          # add two commits
got init --repo .
got publish --repo . --pointer /tmp/got-g6/p2.json --listen 127.0.0.1:0
```

```
sequence 1
chunks 2 (new 2, already staged 0)
```

A different repository ID means a different key and therefore a different `state.json`, so
"already staged" is 0 here — the fork writes its own copies. What matters is the info-hashes,
which `got resolve` prints:

```
$ got resolve --pointer /tmp/got-g6/p1.json | grep artifact     # upstream
artifact e6596ab56b04906272692d6a73ffc427b6712a46 ac52adc1cf2c8d355217e2524c9a7c9806b33c1543b4fe3497da4573e63cc7af 2001542 bytes
artifact 3fb36a6a330b284c1478bf60c2b4a22428d3d874 1abc4826817d63ff2e0d6f6d58e7c585bc6bbddc2daa4ee787dbb849fa0d259c 400468 bytes
$ got resolve --pointer /tmp/got-g6/p2.json | grep artifact     # fork
artifact e6596ab56b04906272692d6a73ffc427b6712a46 ac52adc1cf2c8d355217e2524c9a7c9806b33c1543b4fe3497da4573e63cc7af 2001542 bytes
artifact 92540e70a2a6efa4fe9bb0803c210fe181e28bd9 b111c54251c6bdfae7793bfb947d061a4333881d926eaaf9d87401263a26ce26 1201082 bytes
```

`e6596ab5…` is the **same torrent** in both repositories — same info-hash, same SHA-256 — because
a chunk's name is the SHA-256 of its bytes. So:

- the swarm serves the fork's clone from whoever holds the upstream's chunks;
- a peer that only has the upstream never downloads the fork's history to serve it;
- and the fork's publish only creates torrents for the one chunk it actually added.

One chunk is re-cut on every fork: the chunk that held the upstream's tip, because appending
commits to that tip changes which commits belong together. Everything else is reused byte for
byte.

Something the fork cannot do: sign its own repository ID with the upstream's key. A fork is a
*different* repository, so a consumer pins whichever ID it trusts (`got resolve --id`). Deciding
that one repository supersedes another is not something the protocol claims.

The fork is also a working copy: it tracks its upstream with `got pull` and reconciles divergence
like any other clone — [§6b](#6b-updating-a-clone-fast-forwards-merges-rebases) walks through it,
including what a rebase does to the fork's own published ref.

---

## 6b. Updating a clone: fast-forwards, merges, rebases

A clone is a working copy, not a burned CD: commit to it, and pull the publisher's next snapshot
on top. `got pull` is the update half of `got clone` — verify, move the branch, update the working
files — and it needs no git either. This transcript uses the quickstart repository from §§3–4:
clone sequence 1, then pull after the publisher's second commit.

```console
$ got clone gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA /tmp/got-pq-quickstart.CP0X4y/literal-copy
Cloning into '/tmp/got-pq-quickstart.CP0X4y/literal-copy'...
remote origin got::follow:gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA
$ got pull --repo /tmp/got-pq-quickstart.CP0X4y/literal-copy --pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json
from f658bc0
to 589b54b
ref refs/heads/main
fast-forward f658bc0..589b54b
```

`--peer` names the address on the publisher's `seeders` line; [§2](#the-limit-that-matters-before-you-plan-a-deployment)
explains when discovery needs it, and without it the pull first asks the DHT and falls back to the
pinned publication, saying so ([§8](#8-sharing-what-you-published)). `from`/`to` are the branch
tips before and after; the working files came with them. That is the normal update, and it is all
a client needs.

The divergence examples below come from a separate run and retain that run's commit IDs. Both
sides work at once: the clone commits; the publisher commits and publishes sequence 5
(*"Locate snapshots by magnet"*):

```console
$ got add NOTES-READER.md && got commit -m "Add a reader-side note"
d66d7fcd40c3ce19c01ecf5a0564c6f7a698054d
$ got pull --peer 127.0.0.1:52988
got: main and the snapshot have diverged; run 'got pull --merge' to create a merge commit, or 'got rebase' to replay main onto it
```

The pull refuses: nothing moved, exit code 1. It did record the snapshot's tip at
`refs/remotes/origin/main` — even a refused pull does that — which is what both remedies read.
A merge keeps both sides' ancestry, so consumers of either side can still fast-forward:

```console
$ got pull --merge --peer 127.0.0.1:52988
from d66d7fc
to 2ee832b
ref refs/heads/main
merged as 2ee832b
$ got log --oneline -n 5
2ee832b Merge remote-tracking branch 'origin/main'
d66d7fc Add a reader-side note
b35a093 Locate snapshots by magnet
46d8026 Add a glossary
c41e34a Sign the snapshots too
```

This merge worked because the two sides touched different files. The same path changed on both
sides is refused — `got` merges whole files, not lines:

```console
$ got pull --merge --peer 127.0.0.1:52988
got: merge "refs/remotes/origin/main" in /private/tmp/got-docs/copy: 1 path(s) changed on both sides (GLOSSARY.md); got merges whole files, not lines — resolve by taking one side with git when it is installed, or replay your side onto the other with 'got rebase'
```

That refusal, too, leaves the branch exactly as it was. The other remedy trades the merge commit
for a linear history: `got rebase` replays your commits onto the recorded snapshot tip, keeping
authors and messages and skipping anything already contained upstream. Prefer it whenever the
branch is yours to rewrite — a fork's branch, which is the case that matters most:

### A fork is a clone that publishes

Clone the upstream, give the fork its own identity, commit, publish — the fork serves its own
chain while `got pull` keeps tracking the upstream it was cloned from:

```console
$ got clone --pointer /tmp/got-docs/notes.pointer /tmp/got-docs/fork2
Cloning into '/tmp/got-docs/fork2'...
remote origin got::follow:/tmp/got-docs/notes.pointer
$ cd /tmp/got-docs/fork2
$ got init --user "Fork Two <f2@example.com>"
$ printf '# Fork two\n\nA second fork, for the git-client story.\n' > F2.md
$ got add F2.md && got commit -m "Fork two's own note"
5a0b383d89a4c850289e0b2a254b41d38b8af050
$ got publish --pointer /tmp/got-docs/fork2.pointer --listen 127.0.0.1:0
sequence 1
chunks 1 (new 1, already staged 0)
pointer /tmp/got-docs/fork2.pointer
seeders [127.0.0.1:53309]
serving; press ctrl-c to stop
```

The upstream then published *"Add a FAQ"* while the fork had its own commit. The pull refuses as
above; this fork takes the rebase remedy:

```console
$ got pull --peer 127.0.0.1:53324
got: main and the snapshot have diverged; run 'got pull --merge' to create a merge commit, or 'got rebase' to replay main onto it
$ got rebase
rebased 1 commit(s) onto 6ba7f48
$ got log --oneline -n 3
6ba7f48 Fork two's own note
14ec312 Add a FAQ
fc57e3e Welcome forks
```

The branch is linear: the fork's note sits on top of the upstream's newest commit, its author and
message intact — the replayed commit is still authored by `Fork Two <f2@example.com>`. But the
fork's sequence 1 named the old tip, and a rebase rewrites: publishing the replayed branch moves
`refs/heads/main` without a fast-forward, and `got publish` says so before sharing anything:

```console
$ got publish --pointer /tmp/got-docs/fork2.pointer --listen 127.0.0.1:0
got: ref refs/heads/main moved without a fast-forward in sequence 2: clones that hold the previous publication cannot fast-forward to this one; they will need 'got pull --merge' (or a re-clone)
sequence 2
chunks 1 (new 1, already staged 0)
pointer /tmp/got-docs/fork2.pointer
seeders [127.0.0.1:53352]
serving; press ctrl-c to stop
```

The publication itself is valid — verified and seeded like any other. What changed is the
audience: every clone holding the fork's sequence 1 is stranded, because their `main` cannot
fast-forward to the replayed tip. A `got` clone in that position gets the same two remedies from
`got pull`; a plain git client's `git pull --ff-only` refuses, and `git merge origin/main`
resolves it locally ([`git.md`](git.md) shows the run). That is the trade: `got pull --merge`
keeps every client fast-forwarding, `got rebase` keeps the history linear at the cost of one
stranded generation. A fork that cares about its clones merges.

---

## 7. Re-seeding after a restart

`got serve` re-seeds the **recorded publications** without minting a new sequence — same
snapshots, same info-hashes, new listen address. The newest publication comes from the
pointer; every earlier one is restored from the `publications/` archive
([§5](#5-what-got-wrote-into-your-git)) as long as its chunks are still staged. A publication
whose staged files are gone — deleted to reclaim space, or a repository directory copied
without its `.git/got/data` — is skipped with a warning on stderr; the rest still come back:

```sh
cd /tmp/got-docs
got serve --repo notes --pointer /tmp/got-docs/notes.pointer --listen 127.0.0.1:0 --no-tracker --no-announce
```

```
share gotp2:AsDGvvIoZa09UzYas2OHIROjfLkqJm4tesb6Qw89bQz7HdEOsMzTiOcs5RdyUNSSfoG6-9bJE7NzcZjiDB20pfIC5ZJTtiSwnX8OpvvMT8muAn55nntmQm_BYpANO49kh2E6_HeiAQR_AAAB8yc
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
sequence 2
chunks 1 (new 0, already staged 1)
infohash 7e799e7b66426fc162900d3b8f6487613afc77a2
magnet magnet:?xt=urn:btih:7e799e7b66426fc162900d3b8f6487613afc77a2&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.2.snapshot.json&xl=10498&x.pe=127.0.0.1:62247
pointer /tmp/got-docs/notes.pointer
seeders [127.0.0.1:62247]
publications [1 2]
serving; press ctrl-c to stop
```

The `publications [1 2]` line names both sequences now being served, oldest first.

Sequence and the info-hash are unchanged, and `new 0` says nothing had to be re-derived: the
same immutable chunks are re-advertised. What changes is the address (`62247` instead of
`61944`) and therefore the `x.pe` hint in the magnet: the locator is immutable, the way to reach
it is not. Re-seeding the archive also revives the magnet links of **older** sequences —
the torrents are held and announced again — so a link handed out before the latest update
works again without asking the publisher for a fresh one. For a seed that stays reachable without
a terminal in the way, leave it to the daemon ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal));
`got serve` stays the tool for one-shot revivals under a service manager, and re-share the
freshly printed link if peers need the new address.

---

## 7a. Seeding a cache you cloned (being a good peer)

`got seed` serves everything a client cache holds: the chunks you downloaded and the snapshot
documents you resolved. It is how a consumer becomes a peer, and it is the only thing that makes
a serverless network self-sustaining — a node that only downloads costs the swarm bandwidth and
returns none.

```sh
got seed --cache /tmp/got-g10/cache --listen 127.0.0.1:0
```

```
cache /tmp/got-g10/cache
torrents 1
seeders [127.0.0.1:64426]
torrent 532751d572ed8cdb48bce7b0461ce95d88e28918
serving; press ctrl-c to stop
```

Reading it:

- `torrents` — how many torrents this cache can serve. Chunks live once in `<cache>/chunks` and
  are shared by every repository in the cache, so cloning a fork after its upstream serves both
  from one copy (see [Forking](#6a-forking-a-fork-seeds-its-upstreams-packs) and
  [`plan.md`](plan.md), the normative decisions).
- `seeders` — the address this process is seeding on. Pass it to peers out of band (it is also
  what `--peer`/`x.pe` expect) or let the DHT announce it.
- `torrent <info-hash>` — one line per torrent held, so you can check that the chunk your fork
  added is really the one being served.
- `upload <info-hash> <bytes>` — printed as the counters grow, every two seconds. It is the
  honest answer to "is this peer actually contributing?", and it is what the multi-seeder
  end-to-end test asserts on.

With `--bootstrap` (or `GOT_DHT_BOOTSTRAP`) every held torrent is also announced to the DHT, and
re-announced every 30 minutes; on ctrl-c the announces are dropped and the process stops
answering, which is as close to "leaving the swarm" as BEP-5 allows. With `--offline` or
`GOT_DHT=off` the node serves without advertising: legal, just not findable.

`got seed` is the deliberate wide case, but it is not the only one. Every command that fetches —
`got clone`, `got pull`, `git fetch` through the helper — holds a serving peer for as long as it
runs, and what that peer serves follows one rule: a torrent is held once its bytes verified, and
only chunks of the repository being fetched are picked up during a download. The exception is the
cache hit: when a fetch answers from a cache that already holds the exact publication, the peer
registers *every* torrent the shared chunk cache describes, chunks of other repositories included,
and announces them until the command exits. Chunks are content-addressed and shared by every
repository in one cache, so a machine that clones repo A and repo B serves both from one copy —
that is the reuse the protocol is built on, not a leak. If you do not want a pull of one
repository to advertise the rest of your cache while it runs, give the command its own
`--cache` (or `GOT_CACHE`) directory; `got serve` and `got seed` have the same answer.

An announce that cannot reach a DHT node is reported and retried, never fatal — a publisher with
no network still publishes:

The warning names the repository whose discovery item could not be published and suggests
`GOT_DHT_BOOTSTRAP`. The snapshot is still signed, staged and seeded and the pointer is written
exactly as usual. Discovery is an addition to publishing, never a prerequisite for it.

### What a cache node really serves

Only verified bytes. A chunk enters `<cache>/chunks` after its info-hash, `sha256` and size were
checked against the signed snapshot, and its `.torrent` is stored beside it so the node can serve
that exact torrent after the downloading process is gone:

```
$ ls /tmp/got-g10/cache/chunks
chunk-261408a2fb05bceb788d57a2169be949424def9e305d839ded7a40e72737d4c7.pack
chunk-261408a2fb05bceb788d57a2169be949424def9e305d839ded7a40e72737d4c7.pack.torrent
```

The two files are one artifact: the name is the content address and the torrent is the descriptor
whose info-hash other peers ask for. Deleting the `.torrent` keeps the bytes cached but makes them
unservable, so leave the pair alone.

Disk cost is paid once per content address, not once per repository: forks, mirrors and repeated
clones of the same history share the same files.

---

## 7b. The daemon: seeding that outlives your terminal

`got daemon` is one background process per user that keeps verified content seeding after the
command that started it has exited. Every `init`, `clone`, `pull`, `publish`, `serve` and `seed`
starts it once (daemon policy `auto`) and hands it the seed before leaving; it has no idle
timeout. Its state is plain, editable JSON files under the state root — `$XDG_STATE_HOME/got`,
else `~/.local/state/got` (`%LOCALAPPDATA%\got\state` on Windows); `registry.json` names what it
seeds. `GOT_DAEMON_STATE_DIR` isolates a state root for a second profile or a test, and
`GOT_NO_DAEMON=1` (or `--no-daemon`) runs a single command without it. There is no database
anywhere in this picture.

The transcripts below continue [§4a](#4a-serving-a-repository-that-already-exists), using
`/tmp/got-docs/notes` and an isolated daemon state root; substitute your own paths. The registered
source is the git dir, where the publisher records and signing key live:

```console
$ export GOT_DAEMON_STATE_DIR=/tmp/got-docs/daemon-state GOT_DHT=off
$ got daemon start --no-tracker
daemon started: pid 71481, version v0.1.2-150-g432616e-dirty, protocol 1, state /tmp/got-docs/daemon-state
$ got daemon repo add /tmp/got-docs/notes/.git
registered got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno (publisher, enabled): /private/tmp/got-docs/notes/.git
$ got daemon status
daemon running: pid 71481, version v0.1.2-150-g432616e-dirty, protocol 1, uptime 9s
trackers: disabled
swarm: listening on 127.0.0.1:62523
$ got daemon repo list
got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno	publisher	/private/tmp/got-docs/notes/.git
$ got daemon repo show got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
  uri:      got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
  kind:     publisher
  source:   /private/tmp/got-docs/notes/.git
  enabled:  true
  degraded: false
```

One daemon seeds everything it is told about: publisher repositories seed straight from their
existing `<git-dir>/got/data` ([§5](#5-what-got-wrote-into-your-git) — nothing is copied into a
second store), and the cache roots under its control contribute what they have verified. What it
must not do is go looking: it seeds registered sources and its own cache roots, never arbitrary
disks.

### The seed survives ctrl-c

After the publish process from §4a has exited, the registered daemon still holds both publications
(four torrents: one chunk and one signed snapshot apiece). A consumer reaches them through the
daemon's `swarm:` address, through the DHT where that is enabled, or through any locator that names
a live peer:

```console
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 4, peers 0, announces 4, tracker_announcing 0
$ got clone --pointer /tmp/got-docs/notes.pointer --peer 127.0.0.1:62523 /tmp/got-docs/daemon-copy
Cloning into '/tmp/got-docs/daemon-copy'...
remote origin got::follow:/tmp/got-docs/notes.pointer
```

Flags go before positional arguments. `--peer` adds an address to dial; pass hints to pointers,
bare magnets and `got pull`, or use a packed link that carries a live `x.pe` address.

### Managing what the daemon seeds

`repo add` registers an eligible source by path — a repository with `got` records, or a cache
root — and refuses anything else; `repo remove` unregisters, `repo rescan` re-checks what is
registered. `jobs` follows the daemon's work in flight:

```console
$ got daemon repo add /tmp/got-g11
got: repo add: path is not a got repository or cache source: /private/tmp/got-g11 has no got publisher or cache records

$ got daemon jobs list
no jobs
```

Both commands print machine-readable JSON with `--json`, which is what a service wrapper reads:

```console
$ got daemon status --json
{
  "running": true,
  "pid": 39101,
  "version": "v0.1.2-137-g9b3762f",
  "protocol": 1,
  "endpoint": "",
  "listen": "local",
  "uptimeSeconds": 961,
  "swarmAddrs": [
    "127.0.0.1:59712"
  ],
  "stateDir": "/Users/muaddib/.local/state/got"
}

$ got daemon statistics --json
{
  "VerifiedBytesDownloaded": 0,
  "VerifiedBytesUploaded": 0,
  "Repositories": 1,
  "Torrents": 2,
  "ActivePeers": 0,
  "Announces": 2,
  "CacheBytes": 0,
  "JobsSucceeded": 0,
  "JobsFailed": 0,
  "RestartRecoveryFailures": 0
}
```

`got daemon stop` ends it; `got daemon start` brings it back, `--foreground` keeps it in the
terminal for a service manager:

```console
$ got daemon stop
daemon stopped
$ got daemon status
daemon not running (state /Users/muaddib/.local/state/got)
```

A second state root is a second profile — an isolated daemon that shares nothing with the
default one:

```console
$ GOT_DAEMON_STATE_DIR=/tmp/got-g11/empty-state got daemon start
daemon started: pid 41516, version v0.1.2-137-g9b3762f, protocol 1, state /tmp/got-g11/empty-state
```

### Pushing through the daemon

The swarm stays read-only for everyone without the key: a BitTorrent peer can fetch and seed, but
there is no way to publish into it anonymously. The one write path is a publication signed by the
repository's key, and the only thing that accepts one is a daemon that holds that key and has the
repository registered writable. `git push` to a `got::` remote — wrapped by `got push` — hands
git's receive-pack conversation to that daemon, which validates the pack in quarantine, commits
the pushed refs, signs the next sequence and starts seeding it: **the push is the publication**.

Push needs canonical git ≥ 2.40 on both ends — the pushing machine (`got push` drives `git push`
through `git-remote-got`) and the daemon host (receive-pack runs git's plumbing; the error is
explicit: `receive-pack requires canonical git; this host has only the built-in engine`).
Everything else in `got`, the daemon included, works with no git on `PATH`.

Continuing the demo from a clone of the published repository:

```console
$ git remote set-url origin got::/tmp/got-g11/pointer.json   # push reads the pointer file
$ git config user.name "Dev Clone"; git config user.email "dev@example.com"
$ printf 'pushed through the daemon\n' > pushed.txt
$ got add pushed.txt && got commit -m "pushed commit"
053bba2aa70b30e575d5222fd9ba27c398ccaf28
$ got push origin main
To got::/tmp/got-g11/pointer.json
   b7d6607..053bba2  main -> main
```

Sequence 2 exists because the clone pushed: the daemon signed it, and the pushed commit is the
snapshot's head. A consumer that clones the pointer now gets the pushed commit:

```console
$ got clone --pointer /tmp/got-g11/pointer.json --peer 127.0.0.1:59712 /tmp/got-g11/consumer
Cloning into '/tmp/got-g11/consumer'...
remote origin got::follow:/tmp/got-g11/pointer.json
$ cat /tmp/got-g11/consumer/pushed.txt
pushed through the daemon
```

The refusals, each with its remedy:

```console
$ git push origin main                                   # the clone's recorded origin is a pin (follow:…)
git-remote-got: git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json: follow:/tmp/got-g11/pointer.json: read follow:/tmp/got-g11/pointer.json: stat follow:/tmp/got-g11/pointer.json: no such file or directory

$ GOT_NO_DAEMON=1 git push origin main                   # no daemon running at all
git-remote-got: git push needs a running daemon with the repository registered: no daemon policy; start one with 'got daemon start' and register the repository with 'got daemon repo add'

$ git push origin main                                   # a daemon that does not hold this repository
git-remote-got: rpc error: code = PermissionDenied desc = remote is read-only: the daemon serving this pointer does not accept pushes
```

The last refusal is the honest one for the caller it names: a push addressed by the repository's
own pointer already knows the repository exists, so a stranger's vaguer refusal ("not writable
through receive-pack") is restated plainly — this daemon does not hold the repository's writable
registration with the signing key. Push through the machine that holds the key, or run the daemon
there.

Authorization is not "knows the pointer": the daemon account pushing must be allowed by the
daemon's user policy, and the repository must be registered writable on the daemon that holds the
signing key. Default policy denies ref deletes and non-fast-forward updates. On a **remote
daemon** — started by its operator with `got daemon start --remote-listen ADDR --remote-tls-cert
… --remote-tls-key … --remote-basic-file …` (and `--remote-source-roots` bounding where
repositories may be registered from; `--remote-public` to confirm a bind beyond loopback) — an
administrator registers over TLS and pushes with `GOT_DAEMON_ENDPOINT` pointing there,
Remote TLS requires TLS 1.3 with X25519MLKEM768 hybrid key exchange and an
ML-DSA-87 certificate chain. Go 1.27 provides the required X.509/TLS support.
P-256, P-384, RSA, Ed25519 and all other classical chains are refused at server
startup and during client verification; there is no classical fallback. The
client checks every certificate through the trusted root, including the root
itself.
Authentication uses `GOT_REMOTE_CA`, `GOT_REMOTE_USER` and `GOT_DAEMON_PASSWORD` (or an echo-free
terminal prompt). `start`/`stop` always administer the local host and refuse a remote endpoint;
`status`, `statistics`, `repo` and `jobs` follow the endpoint when one is set. A remote clone or
pull materializes the verified mirror on the daemon host — the checkout on your machine is still
yours, and still local. The normative design — control API, quarantine and the atomic commit
point, policy, crash recovery, and the acceptance evidence — is
[`plan/daemon.md`](plan/daemon.md).

---

## 8. Sharing what you published

Share the **`share` line** `got publish` / `got serve` prints. The got2 form is about 160
characters (153 in this run), so it survives a chat message or email unedited:

```
gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA
```

It carries four facts and nothing else: the 80-byte got2 identity payload, the exact sequence it
pins, the info-hash of the signed snapshot torrent, and the peer addresses to ask. Legacy gotp1
links retain their 32-byte got1 payload and original format; prefix/version mismatches are rejected.
The artifact list is not in the link because the signed snapshot carries it.

Whoever receives it clones with the line as the only input — no pointer file, no edit, no
knowledge of your machine:

```console
$ got clone gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA /tmp/got-pq-quickstart.CP0X4y/literal-copy
Cloning into '/tmp/got-pq-quickstart.CP0X4y/literal-copy'...
remote origin got::follow:gotp2:Asam-zt8BTasmmwEVwHGSGoOnlHy2sgQURsgrdxbUQGiWON7wu167M_Y4s5PYdLiFL3oZR20paIAPEOKJsdTsKGKzcwCwF44tG9L4mVwc04fAaYDejJMnQIgMSNp7m4PCBDwlj7sAQR_AAAB6PA
```

The origin of that clone is the packed link with a `follow:` marker in front of it, and that marker
is what makes the workflow work: the clone is exactly the publication that was shared, and later
fetches ask for the repository's newest publication, falling back to the pin when nobody answers.

```console
$ got pull
from 0a18d19
to f99c428
ref refs/heads/main
fast-forward 0a18d19..f99c428
```

There is nothing else to remember: no repository ID, no `--peer`, no edited remote. When the name
cannot be resolved — offline, or the DHT cannot see the publisher — the pinned publication answers
from the cache and the pull reports it, because following is an improvement over the pin, never a
requirement:

```console
$ got pull --offline
Already up to date.
```

A clone made before this marker existed still works. `got pull` prints both remedies:
`got pull --follow` for one update, or `got remote set-url origin got::follow:<locator>` to make
following permanent.

The longer forms still work, and `got publish` prints them for callers that need them:

- **magnet link** — the same snapshot, addressed by its info-hash:

  ```
  magnet:?xt=urn:btih:a6037a324c9d0220312369ee6e0f0810f0963eec&dn=got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7.1.snapshot.json&xl=10436&x.pe=127.0.0.1:59632
  ```

  `xt=urn:btih:…` names the snapshot document's own torrent; `dn` and `xl` are the snapshot file's
  name and length (cross-checks only); `x.pe` is the publisher's address. The address is
  optional: strip everything after the info-hash and the bare `magnet:?xt=urn:btih:<hash>`
  still works wherever discovery is on (`GOT_DHT=on`) — the consumer then finds the swarm the
  same way a `got2…` name does, and announces what it verified like any other member. With
  discovery off the bare form is refused up front with the remedy, so the safest thing to send
  is the line exactly as printed.
- **pointer file** — a local path, which is what you want for CI, a shared disk or the same
  machine.
- **torrent file** (`--torrent repo.torrent`) — the same snapshot torrent as a BitTorrent
  document, which is what you want when a file travels better than a message: an attachment in a
  ticket, a download directory, a USB stick, a script that moves files around. It is about 190
  bytes and carries the publisher's addresses under `nodes` (BEP 5), so a receiver needs no
  discovery. The info-hash inside is the one the magnet link carries, so the two describe the same
  bytes.
- **repository name** (`got2…`) — resolved through the DHT, always to the newest publication.

A torrent file is handed over the same way a link is. Publish or re-seed with `--torrent`, send
the file, and the receiver clones from it — no editing, and the origin it records is the link, not
the path:

```console
$ got serve --repo /tmp/got-docs/notes --pointer /tmp/got-docs/notes.pointer --torrent /tmp/got-docs/repo.torrent --listen 127.0.0.1:0 --no-tracker --no-announce
share gotp2:AsDGvvIoZa09UzYas2OHIROjfLkqJm4tesb6Qw89bQz7HdEOsMzTiOcs5RdyUNSSfoG6-9bJE7NzcZjiDB20pfIC5ZJTtiSwnX8OpvvMT8muAn55nntmQm_BYpANO49kh2E6_HeiAQR_AAAB9HM
repository got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno
sequence 2
chunks 1 (new 0, already staged 1)
infohash 7e799e7b66426fc162900d3b8f6487613afc77a2
magnet magnet:?xt=urn:btih:7e799e7b66426fc162900d3b8f6487613afc77a2&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.2.snapshot.json&xl=10498&x.pe=127.0.0.1:62579
pointer /tmp/got-docs/notes.pointer
seeders [127.0.0.1:62579]
publications [1 2]
torrent /tmp/got-docs/repo.torrent
serving; press ctrl-c to stop
```

```console
$ got clone --torrent /tmp/got-docs/repo.torrent /tmp/got-docs/torrent-copy
Cloning into '/tmp/got-docs/torrent-copy'...
remote origin got::follow:magnet:?xt=urn:btih:7e799e7b66426fc162900d3b8f6487613afc77a2&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.2.snapshot.json&xl=10498&x.pe=127.0.0.1:62579
```

```console
$ git -C /tmp/got-docs/torrent-copy config --get remote.origin.url
got::follow:magnet:?xt=urn:btih:7e799e7b66426fc162900d3b8f6487613afc77a2&dn=got2yddl54rimwwt2uzwdkzwhbzbcorxzojkezxc26wg7jbq6plnbt5r3uiowdgnhchhftsro4sq2sjh5an27plmse5tonyzryqmdw2kl4qc4wjfhnrewcox6dvg7pge7sno.2.snapshot.json&xl=10498&x.pe=127.0.0.1:62579
```

The file works as the first argument too (`got clone repo.torrent copy`), and `got pull --torrent`
updates an existing clone from a newer file. A document with an empty `nodes` list names the
snapshot but no machine to ask, so add the address you can reach with `--peer ADDR`, or rely on
discovery: the DHT, or a tracker the publication names (see [Trackers](#trackers))
— got ships no tracker server of its own.

### Why a link is not a trust root

A packed link or a magnet is unauthenticated input: anyone can hand you one. Neither carries a
signature, and neither needs to — they decide *where* bytes come from, and the normal order then
runs unchanged and can only fail:

signature → repository/format → sequence monotonicity → per-chunk info-hash + sha256/size →
`git index-pack` → `git fsck --strict` → applied refs equal the signed refs map.

So a hostile link can waste your time and point you at the wrong torrent; it cannot inject
content, and it cannot roll you back — the sequence rule is enforced from your cache, not from
the link. Rejected forms exit non-zero with the reason, e.g.:

```console
$ got resolve --magnet 'magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&ws=http://webseed.example/file'
got: invalid magnet link: parameter "ws" is not supported in magnet v1

$ got clone 'gotp2:!!!!' copy
got: invalid packed link: illegal base64 data at input byte 0
```

A link that names no reachable machine is refused the same way, because dialling it can only time
out:

```console
$ got clone 'magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&x.pe=0.0.0.0:6882' copy
got: invalid magnet link: x.pe "0.0.0.0:6882": peer address "0.0.0.0:6882" is not dialable: 0.0.0.0 names no single host
```

### Which locator to send

| you want | send |
| --- | --- |
| the shortest thing that works in a chat message | the `share gotp2:…` line |
| a link a BitTorrent-minded reader will recognise | the `magnet:` line |
| a file, for a script or a machine you control | the pointer file |
| a file that any BitTorrent-minded tool recognises | the `.torrent` file `--torrent` writes |
| "just the name" that always follows your latest publication | the `repository got2…` line, resolved through the DHT |

Every one of those is a pin, and every pin follows: a clone records the locator it was given with a
`follow:` marker in front of it, including a pointer file, whose own document names the repository.
The clone itself stays exactly what was shared.

### Trackers

A tracker is BitTorrent's original way for swarm members to find each other. It is an availability
hint, never a verification input or a requirement: DHT, peer hints and PEX still work without one.
`got` ships no tracker **server**, but tracker announces are enabled by default.

At publication, seeding, fetching and daemon startup, got uses a cached copy of
[`ngosang/trackerslist`](https://github.com/ngosang/trackerslist)'s `trackers_best.txt`. A missing
or stale copy is refreshed from GitHub first, then the project page and jsDelivr mirrors. The cache
is `$GOT_CACHE/trackers/best.txt` plus `best.json`, is fresh for 24 hours, and refresh has an
8-second overall bound. If every source fails, got warns and uses the stale cache or its embedded
20-tracker snapshot. Updating the list never changes an info-hash: announce URLs live outside the
torrent's signed info dictionary.

Three mutually exclusive flags replace that default on `got resolve`, `clone`, `pull`, `publish`,
`serve`, `seed`, and `daemon start`:

- `--tracker URL[,URL…]` supplies an explicit BEP 12 tier. Repeat it for multiple tiers;
  `GOT_TRACKERS` is the environment equivalent, with newlines between tiers.
- `--tracker-list FILE_OR_URL` reads tiers from a local file, `file:` URL, or HTTP(S) URL;
  `GOT_TRACKER_LIST` is the environment equivalent. Missing, oversized, malformed, and non-200
  explicit inputs fail instead of silently selecting the public default.
- `--no-tracker` (`GOT_NO_TRACKER=1`) disables configured, pointer, magnet, and metainfo trackers.
  Publishing with it also strips old announce URLs from reused metainfo. DHT behavior is unchanged.

`got publish --tracker URL` writes the explicit URL into every torrent the publication stages,
into the pointer, and onto the printed magnet. An individual tracker that is down does not fail a
publish, clone or fetch: announce failures are debug-level noise. The transcript uses a stand-in
URL on purpose — nothing has to answer:

```console
$ got publish --tracker http://tracker.example:6969/announce
sequence 1
chunks 1 (new 1, already staged 0)
pointer /private/tmp/got-session/repoB/.git/got/pointer.json
seeders [192.168.0.137:61822]
tracker http://tracker.example:6969/announce
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
```

The pointer carries the same list as a BEP 12 tier array, next to `peers`:

```console
$ grep -o '"trackers":.*' /private/tmp/got-session/repoB/.git/got/pointer.json
"trackers":[["http://tracker.example:6969/announce"]]}
```

Seeding and announcing: `got publish` announces `started` itself and keeps announcing while it
runs. The daemon uses the default list, or the explicit choice handed off by publish; `got daemon
start --tracker`, `--tracker-list`, and `--no-tracker` select its process-wide behavior. The
examples below isolate the daemon's state root with `GOT_DAEMON_STATE_DIR` — the documented
isolation switch — so they do not touch a daemon you may already be running:

```console
$ GOT_DAEMON_STATE_DIR=/tmp/got-session/dstate got daemon start --tracker http://tracker.example:6969/announce
daemon started: pid 45604, version v0.1.2-147-g5d1e6c9, protocol 1, state /tmp/got-session/dstate
$ GOT_DAEMON_STATE_DIR=/tmp/got-session/dstate got daemon repo add /tmp/got-session/repoB/.git
$ GOT_DAEMON_STATE_DIR=/tmp/got-session/dstate got daemon status
daemon running: pid 45604, version v0.1.2-147-g5d1e6c9, protocol 1, uptime 5s
trackers: http://tracker.example:6969/announce
swarm: listening on 127.0.0.1:61833
$ GOT_DAEMON_STATE_DIR=/tmp/got-session/dstate got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 2, peers 0, announces 2, tracker_announcing 2
```

The gauge counts mounted torrents that carry announce URLs — a liveness signal, not a success
count. It is 0 under `--no-tracker` or `--no-announce`, and 2 here because the configured tracker
is injected into every torrent the daemon mounts. Changing a running daemon's tracker list or
disabled state is a stop and a start; `daemon start` refuses to disagree silently, and `daemon
status` reports `trackers: disabled` for the kill-switch.

A magnet that carries `tr=` is accepted and announces to those URLs. With DHT off, those trackers
can be the only peer-discovery source, including for the initial BEP 9 metadata exchange. With
trackers disabled, a peerless magnet needs a peer hint or DHT; `--no-tracker` deliberately keeps
that refusal even when the locator or its exact metainfo contains announce URLs.

Announcing to a tracker tells the tracker operator your address — the same disclosure the DHT and
PEX make to every peer ([§11](#11-security-model-publishers-side)). The default public list
therefore has a privacy cost as well as an availability benefit; use `--tracker-list` for a
private set or `--no-tracker` to opt out. `--no-announce` is different: it seeds without DHT or
tracker announces but leaves publication carrier lists intact on disk.

### What does not work yet, and why

- Reachability depends on the network between you and the consumer. `got` listens on every
  interface and advertises a routable address, and asks the router to map the port over UPnP; when
  there is no route, or no mapping and no public address, a consumer elsewhere cannot dial in.
- **A name and a link disagree about which address is dialable, on purpose.** A repository name
  resolves through the DHT, which sees you from outside and therefore advertises your
  externally-visible address; a link carries the address the publisher could dial, which on a LAN
  is the LAN one. A `follow:` origin merges both: name resolution carries the link's peers along,
    so following works on a LAN without typing anything. When a bare repository ID resolves to an
    address you cannot reach and there is no link to borrow hints from, pass `--peer ADDR` to
    `got pull`. A `follow:` pull reports the failed name lookup, then falls back to the pin and
    prints the same `--peer` remedy.
- A snapshot resolved once is cached by info-hash and re-reported as `cached true` when the
  publisher is gone — that is a cache hit, never a freshness claim.
- A packed link pins one publication. If its peers have all gone and the repository cannot be
  resolved by name either, the link is as dead as the seeding: get a fresh `share` line from the
  publisher (`got serve` prints one again).
- Public-swarm scale, carrier-grade NAT traversal and magnet/DHT-only clients remain untested. What
  is proven — NAT traversal through a forwarded port, UPnP port mapping, a mainstream third-party
  client, and three seeders serving two dozen concurrent consumers — is shown with transcripts in
  [`platforms.md`](platforms.md); [`decentralization.md`](decentralization.md) states the boundary.

---

## 9. Verifying your own publication

Resolve the pointer to see exactly what a consumer would trust. This is the sequence-2 publication
from [§6](#6-publishing-an-update):

```console
$ got resolve --pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json
repository got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
sequence 2
digest 92a9dff5421e22bb949dfa7dc37cfde498083f903c3bae543f4ab615f78df0be
head refs/heads/main 589b54bbecef57b9407baa1a9800f8e903768102
cached false
ref refs/heads/main 589b54bbecef57b9407baa1a9800f8e903768102
artifact 35c4c9b96cf8cd93c3165fe73b4967312e1d2d05 8d80bf4a4262ab385a90054f63cc4c13f78e7ee8481192050e47f176aa2fc530 508 bytes
```

[§6b](#6b-updating-a-clone-fast-forwards-merges-rebases) shows the corresponding clone and pull.
A pull with nothing new published is a no-op: the cache already holds the exact snapshot, so no
chunk is transferred and the command prints `Already up to date.` A clone's recorded origin keeps
`git fetch` and `git pull` working as long as `git-remote-got` is on `PATH` (`make install` puts it
in `<GOPATH>/bin`).

The consumer keeps one cache directory per repository ID (`$GOT_CACHE`, else
`$XDG_CACHE_HOME/got`, else `~/.cache/got`), plus a chunk store shared by every repository in
that cache root. After the two-publication run above, `find . -maxdepth 2 -print | sort` in
`/tmp/got-pq-quickstart.CP0X4y/consumer-cache-2` printed:

```
.
./cache.lock
./chunks
./chunks/chunk-8d80bf4a4262ab385a90054f63cc4c13f78e7ee8481192050e47f176aa2fc530.pack
./chunks/chunk-8d80bf4a4262ab385a90054f63cc4c13f78e7ee8481192050e47f176aa2fc530.pack.torrent
./chunks/chunk-aefb3f884e28bea5ba557cb91f3523065a57f8a0dd580e3b90b27c01975cd2f1.pack
./chunks/chunk-aefb3f884e28bea5ba557cb91f3523065a57f8a0dd580e3b90b27c01975cd2f1.pack.torrent
./magnets
./magnets/a6037a324c9d0220312369ee6e0f0810f0963eec
./repos
./repos/got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
./trackers
./trackers/best.json
./trackers/best.txt
```

`chunks/` sits next to `repos/` on purpose: a chunk's name is its SHA-256, and its bytes are
checked against the *signed* digest before `index-pack` sees them, so one store safely serves
every repository. Clone the fork after its upstream and only the fork's new chunks are
transferred.

`mirror.git` is the verified bare mirror that `git upload-pack` serves; `state.json` records the
highest verified sequence and its digest, which is what rejects a rollback. `lock` keeps two
fetches of the same repository from racing. Deleting the directory is safe — the next fetch
re-verifies and re-downloads from peers.

With a pointer or magnet, `--id <repository>` additionally pins the expected identity; a snapshot
for a different repository is refused:

```console
$ got resolve --pointer /tmp/got-pq-quickstart.CP0X4y/pointer.json --id got1wrong --offline
got: snapshot is for a different repository: pointer names got2y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7, requested got1wrong
```

---

## 10. What stays read-only, and what is refused

The swarm is read-only for anyone without the repository's signing key: an anonymous BitTorrent
peer can fetch and seed, but there is no way to publish into it. The one write path is the
daemon's authenticated push ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)), which
signs and publishes exactly like `got publish` does.

Inputs that cannot be published honestly are refused loudly rather than published partially:

```sh
cd /tmp/sha256repo
got init --repo .
got publish --repo . --pointer /tmp/s256.json
```

```
got: unsupported git object format: "sha256" (got supports SHA-1 repositories only)
got: unsupported git object format: "sha256" (got supports SHA-1 repositories only)
```

Also refused: shallow or partial repositories, alternates, symlinks inside the seeding data directory,
LFS payload expectations, and metainfo above the size cap.

---

## 11. Security model (publisher's side)

What a consumer verifies before a single object reaches Git, in this order:

1. ML-DSA-87 signature over canonical snapshot v2 bytes under `got/snapshot/v2\x00` (the signed
   struct has an empty `signature` field). The signed `publicKey` must match the got2 ID's SHA-384
   commitment. Legacy Ed25519/v1 input requires `GOT_ALLOW_LEGACY_ED25519=1` and is never a fallback.
2. Repository ID and snapshot format.
3. Sequence monotonicity — a lower sequence, or an equal sequence with a different digest, is
   fatal (rollback protection).
4. Per chunk: info-hash plus signed sha256 and size.
5. Every chunk is `git index-pack`ed into a staging mirror — a thin pack, or a pack whose bytes
   fail the signed digest, is refused — then `git fsck --strict`.
6. Applied refs must equal the signed refs map exactly.

Consequences for you as a publisher:

- **The ML-DSA-87 commitment is the project identity.** Explicit got1 migration creates a new got2
  repository ID; it is not an in-place update and consumers must learn it.
- **Torrents leak peer IPs and have no access control.** Every peer you gain can see the other
  peers' addresses, and a tracker your publication names sees the address of everyone who
  announces to it. Publish public repositories only; there is no private mode.
- **Everything published is permanent-ish.** Sequence *n* stays verifiable forever; you cannot
  revoke a snapshot, only supersede it. If a secret ever lands in a published commit, rotate the
  secret — deleting history does not unpublish it.
- **The pointer is unauthenticated input.** It is only a hint: signature, digests and info-hash
  decide what gets used, which is why editing locations is harmless.

---

## 12. Troubleshooting

| Symptom | Cause / fix |
| --- | --- |
| `repository is not initialised for publishing: no signing key at ...` | Run `got init --repo <repo>` once; the key pair lives in `<git-dir>/got/keys/repository.mldsa87.pem`. |
| `post-quantum repository migration required` | The publisher still has a got1 key. Run `got init --post-quantum`; ordinary init and publish never rotate it silently. Share the new got2 ID. |
| `legacy Ed25519 snapshot authentication is disabled` | Set `GOT_ALLOW_LEGACY_ED25519=1` only while fetching a legacy got1 publication for migration. This does not enable new Ed25519 publication and must not be used to bypass a failed v2 verification. |
| `unsupported git object format: "sha256"` | SHA-256 repositories are out of scope; convert to SHA-1 or publish elsewhere. |
| `peer address "0.0.0.0:6882" is not dialable: 0.0.0.0 names no single host` | A `--peer`/`GOT_PEERS` hint named a wildcard or multicast address. Pass the address another machine would use: `192.168.1.20:6882` or `publisher.example.net:6882`. |
| `peer address "nas": address nas: missing port in address` / `peer address "nas:0" has no dialable port` | Hints need a real port: the seeding side printed `seeders [192.168.1.20:52413]`, use that whole value. |
| Only your own machine can clone | The publisher's announce address was a LAN address and the consumer is outside that LAN: the DHT advertises what the host can see, and NAT keeps the rest out. Put both on the same network, pass `--peer <public-host>:<port>`, or forward the port. |
| `serving; press ctrl-c to stop` then the terminal closes | The daemon that `init`/`publish` auto-started keeps the publication seeded ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)) — check with `got daemon status`. With the daemon off (`GOT_NO_DAEMON=1`) or stopped, restart seeding with `got serve --pointer <pointer>`. |
| `git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json` | The origin pins a publication (`follow:…`) or names something else entirely. Pushes read the pointer file: `git remote set-url origin got::<path>/pointer.json`, then push ([§7b](#7b-the-daemon-seeding-that-outlives-your-terminal)). |
| `git push needs a running daemon with the repository registered` | No daemon answered at the state root: start one (`got daemon start`) and make sure the repository is registered — `init`, `publish` and `serve` register automatically, or `got daemon repo add <git-dir>`. |
| `remote is read-only: the daemon serving this pointer does not accept pushes` | The daemon you reached does not hold this repository's writable registration with the signing key. Push through the daemon on the machine that holds the key, or register the publisher source there (`got daemon repo add`; remote administrators do it over TLS). |
| `got push needs a canonical git on PATH` / `receive-pack requires canonical git; this host has only the built-in engine` | Push is the one `got` flow that needs git: install git ≥ 2.40 on the pushing machine and on the daemon host that receives. Everything else, the daemon included, runs without it. |
| Consumer says `Already up to date.` | Correct: the cache holds that exact snapshot. Publish a new commit to move the sequence. |
| `dht discovery is disabled: the locator names no peers and discovery is off …` | A magnet with no `x.pe` needs discovery to find its swarm: set `GOT_DHT=on` (and `GOT_DHT_BOOTSTRAP` for a private swarm), pass `--peer <addr>`, or use the whole link `got publish`/`got serve` printed, which carries the publisher's address. |
| `magnet could not be resolved and nothing is cached` | The publisher is gone and this cache never verified that info-hash: restart it (`got serve`) and use the link it prints. |
| `got resolve --magnet` prints `cached true` | The publisher was unreachable; the descriptor came from the local cache. It is a cache hit, not proof the publication is still being served. |
| Publishing a small change re-sends too much | Chunks are the unit of transfer, so `--chunk-bytes 256k` (or `GOT_CHUNK_BYTES`) splits the history further and bounds what an update costs. The default is 512k; the trade is more torrents for a smaller update, measured in [`concepts.md`](concepts.md#what-an-update-costs-and-the-knob-that-decides-it). |
| The seeder saturates the link | Cap it: `got serve --max-upload 500k --max-peers 20`, or set `GOT_MAX_UPLOAD`/`GOT_MAX_DOWNLOAD`/`GOT_MAX_PEERS` once in the service unit. The header then reports `limits upload 500k/s, peers 20/torrent`; an absent flag means unlimited. A capped seeder queues the consumers it cannot admit: they keep retrying until a slot frees, so a cap slows a crowd instead of locking it out. |
| The cache keeps growing | It does, by design: every verified snapshot stays. Bound it with `got cache prune --keep 2` (see [`concepts.md`](concepts.md#the-consumer-cache)); `got cache info` shows what is there first, `--dry-run` shows what would go. |
| Output is noisier than expected, or you want the libraries' own detail in a bug report | Run the same command with `GOT_DEBUG=1`. The torrent libraries are silent by default, so anything they print then is theirs, not `got`'s. |
| `parameter "ws" is not supported in magnet v1` | This build honours `tr=` (trackers, [§8](#trackers)) but has no webseed or discovery service; remove `ws`/`as`/`xs` rather than expecting them to be ignored. |
| `git-remote-got not found next to got in ...; run make build first` | `got clone` needs `git-remote-got` on `PATH` or beside `got`. Use `make build`/`make install`, not a bare `go build ./cmd/got`. |

---

## 13. Related documents

- [`../README.md`](../README.md) — what `got` is, install, the command map, limits.
- [`concepts.md`](concepts.md) — how a publication is built and verified: chunks, snapshots, cache layout, security model.
- [`decentralization.md`](decentralization.md) — the no-server model, threat model, offline behaviour, and what is shipped versus specified.
- [`git.md`](git.md) — using a publication from plain `git` through `git-remote-got`.
- [`plan/daemon.md`](plan/daemon.md) — the seeding daemon and the authenticated push: normative design, control API, acceptance evidence.
- [`plan.md`](plan.md) — normative protocol decisions and the milestone history behind them.
- [`feasibility.md`](feasibility.md) — evidence-backed spec (research output).
- [`production-readiness.md`](production-readiness.md) — the observed gaps that stand between this and daily use, ranked, each with an issue.
- [`licensing.md`](licensing.md) — dependency-license audit.
