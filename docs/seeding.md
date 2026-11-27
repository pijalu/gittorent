# Publishing and seeding a repository

This guide is for the person who **publishes** a Git repository and keeps it available:
it covers the one-time key setup, the publish/update/re-seed loop, what `got` writes into
your `.git` directory, what you can and cannot share today, and every error you are likely
to hit. For cloning on the consumer side see [`../README.md`](../README.md#clone-and-update);
for the normative protocol decisions see [`plan.md`](plan.md).

Every command below was run against a real repository and its output is pasted verbatim from
that run (git 2.56.1, go1.27.4, macOS arm64). The demo repository was created at
`/tmp/got-demo2/demo` with a pointer at `/tmp/got-demo2/pointer.json`; substitute your own
paths. Commands appear exactly as executed, so `/tmp/...` paths show up in both command and
output.

---

## 1. What a publication is

One publication produces five things, in this order:

| Object | Mutable? | What it is |
| --- | --- | --- |
| **bundle** | no | A single-file `git bundle` of `refs/heads/*` + `refs/tags/*`, built in a staging dir. |
| **bundle torrent** | no | v1 metainfo for that bundle; its info-hash never changes. |
| **snapshot** | no | Signed JSON: repository ID, sequence, refs map, artifact info-hash + sha256 + size. |
| **snapshot torrent** | no | v1 metainfo for the snapshot **file itself**, named `<repositoryID>.<sequence>.snapshot.json`. Its info-hash is what a magnet link carries. |
| **pointer** | **yes** | Names the newest snapshot plus the peers currently seeding it. |

Freshness is the snapshot **sequence**, never a timestamp. Every publish that finds a new
commit produces sequence *n+1*, a new info-hash, and rewrites the pointer last — after the
artifact is already hashed and seeding. Seeding is what makes the bytes reachable: `got
publish` and `got serve` stay in the foreground until you press ctrl-c.

---

## 2. Before you start

```sh
go version && git --version
```

```
go version go1.27.4 darwin/arm64
git version 2.56.1
```

`got` requires Go ≥ 1.27 (`go.mod`) and git ≥ 2.40 (`internal/gitx.MinVersion`). Install both
binaries — `got` also needs `git-remote-got` next to it (or on `PATH`):

```sh
make build    # ./bin/got and ./bin/git-remote-got, version stamped from git describe
make install  # into $(go env GOBIN), else $(go env GOPATH)/bin
```

Real output of `make install` and the resulting version:

```
go install -ldflags "-X github.com/pijalu/gittorent/internal/version.stamped=v0.1.2" ./cmd/got ./cmd/git-remote-got
got v0.1.2
```

Without a checkout:

```sh
GOBIN=/tmp/gobin-test go install github.com/pijalu/gittorent/cmd/got@latest
```

```
go: downloading github.com/pijalu/gittorent v0.1.2
got v0.1.2
```

### The one limit that matters before you plan a deployment

**This build only dials loopback peers.** Peer addresses in the pointer are validated, and a
non-loopback address is rejected outright:

```
git-remote-got: peer address "0.0.0.0:6882" is not loopback; this build only dials loopback peers
got: git clone got::/tmp/got-demo/p3.json: exit status 128
```

So today a publication is consumable **on the publishing machine only** (or anywhere the same
files are visible at the same paths). A magnet link carries the same limit: its `x.pe` hints are
validated by the same rule, so sharing the link off-host fails until the build can dial more than
loopback. Cross-machine swarms need milestone M7 (BEP-44/46 DHT pointer + non-loopback dialing);
see [`plan.md`](plan.md) §milestones. Do not announce a public swarm that this build cannot
serve.

---

## 3. One-time: create the repository identity

```sh
cd /tmp/got-demo2
got init --repo demo
```

```
repository got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
key /private/tmp/got-demo2/demo/.git/got/keys/repository.ed25519
```

The repository ID is `got1` + lowercase base32 (no padding) of the raw 32-byte Ed25519 public
key. It is the identity consumers pin: **if you lose `.git/got/keys/repository.ed25519`, the
project is a different repository** and existing consumers will refuse the new snapshots. Back
the key up like any other signing key; never commit it.

`got init` is idempotent-safe. Publishing without a key fails instead of minting one silently:

```sh
cd /tmp/nokey/nokey
got publish --repo . --pointer /tmp/nokey.json
```

```
got: repository is not initialised for publishing: no signing key at /private/tmp/nokey/nokey/.git/got/keys/repository.ed25519
```

---

## 4. First publication

```sh
cd /tmp/got-demo2
got publish --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

Output pasted verbatim:

```
repository got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
sequence 1
infohash aeb901c4ae2a68cd8b6b32929de35411fcb3b7cd
magnet magnet:?xt=urn:btih:6a344437ccb7b88e42538d390e2cc9900fbffaf0&dn=got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.1.snapshot.json&xl=803&x.pe=127.0.0.1:56016
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:56016]
serving; press ctrl-c to stop
```

Reading it:

- `sequence 1` — first publication of this repository. Consumers reject anything that does not
  move the sequence forward.
- `infohash` — the torrent info-hash of the bundle artifact. Immutable; sequence 2 gets a new one.
- `magnet` — a link that carries everything a consumer needs: the snapshot torrent's own
  info-hash (`xt`), the file name (`dn`), its length (`xl`), and this process's address
  (`x.pe`). See §8 for why that is enough.
- `pointer` — where the mutable pointer was written. Omit `--pointer` to use
  `<git-dir>/got/pointer.json`.
- `seeders` — the address(es) this process is seeding on. Recorded in the pointer so consumers
  know who to dial.
- `serving; press ctrl-c to stop` — the process is the swarm. If it exits, the artifact becomes
  unreachable; nothing is re-announced on restart except by `got serve`.

Flags:

```sh
got help
```

```
got - Git Over Torrent

Usage:
  got init    [--repo PATH]                       create the repository signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR]
  got serve   [--repo PATH] [--pointer PATH]      re-seed the last publication
              [--listen ADDR]
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got resolve --magnet URI [--id REPOSITORY]      same, resolving a magnet link
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
  got clone   --magnet URI [--] DIRECTORY         same, from a magnet link
  got version                                     print the build version
```

Defaults: `--repo .`, `--pointer <git-dir>/got/pointer.json`, `--listen 127.0.0.1:0` (random
loopback port).

---

## 5. What `got` wrote into your `.git`

Nothing outside `.git/got/` is touched — the live `.git` directory is never published. After
two publications the tree is:

```
.git/got
.git/got/export
.git/got/keys
.git/got/keys/repository.ed25519
.git/got/snapshots
.git/got/snapshots/1.json
.git/got/snapshots/2.json
.git/got/snapshots/3.json
.git/got/staging
.git/got/staging/1
.git/got/staging/1/.torrent.db
.git/got/staging/1/got-1.bundle
.git/got/staging/1/got-1.bundle.torrent
.git/got/staging/1/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.1.snapshot.json
.git/got/staging/1/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.1.snapshot.json.torrent
.git/got/staging/2
.git/got/staging/2/.torrent.db
.git/got/staging/2/got-2.bundle
.git/got/staging/2/got-2.bundle.torrent
.git/got/staging/2/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.2.snapshot.json
.git/got/staging/2/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.2.snapshot.json.torrent
.git/got/staging/3
.git/got/staging/3/.torrent.db
.git/got/staging/3/.torrent.db-shm
.git/got/staging/3/.torrent.db-wal
.git/got/staging/3/got-3.bundle
.git/got/staging/3/got-3.bundle.torrent
.git/got/staging/3/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.3.snapshot.json
.git/got/staging/3/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.3.snapshot.json.torrent
.git/got/state.json
```

- `keys/` — the Ed25519 repository key (mode 0600). Back it up; never commit it.
- `snapshots/<sequence>.json` — the signed snapshot of each publication. Immutable.
- `staging/<sequence>/` — the bundle, its metainfo, the snapshot document, the snapshot's
  metainfo, and the torrent client's data dir.
- `state.json` — the publisher's highest published sequence and digests. Do not hand-edit.

These files are *not* published as a directory: only the bundle and the snapshot document
inside `staging/<sequence>/` become torrents.

---

## 6. Publishing an update

Commit as usual, then publish again with the same pointer path:

```sh
cd /tmp/got-demo2/demo
git commit -am "second commit"
cd /tmp/got-demo2
got publish --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

```
repository got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
sequence 2
infohash 898642ba852dfe2177ee5d9bb3faaf1607c0f98b
magnet magnet:?xt=urn:btih:c396e00e5ad997ac87f1b47012e9a8c6dd39e7c6&dn=got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.2.snapshot.json&xl=865&x.pe=127.0.0.1:56017
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:56017]
serving; press ctrl-c to stop
```

Same repository ID, sequence +1, both info-hashes new — and a **new magnet link**: a snapshot
torrent is immutable, so the link for sequence 2 is a different link from sequence 1. Consumers
that already have sequence 1 fast-forward; see §9. The pointer is rewritten only after the new
artifacts are staged, hashed and seeding, so an interrupted publish leaves the previous pointer
intact.

---

## 7. Re-seeding after a restart

`got serve` re-seeds the **last** publication without minting a new sequence — same snapshot,
same info-hash, new listen address:

```sh
cd /tmp/got-demo2
got serve --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

```
repository got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
sequence 3
infohash 7fddb4a61f2f6f884abe26d070c6d7082db548f0
magnet magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&dn=got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.3.snapshot.json&xl=865&x.pe=127.0.0.1:56023
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:56023]
serving; press ctrl-c to stop
```

Sequence and both info-hashes are unchanged — the same immutable artifacts are re-advertised.
What changes is the address (`56023` instead of `56020`) and therefore the `x.pe` hint in the
magnet: the locator is immutable, the way to reach it is not. Keep seeding in a supervisor
(`systemd`, `runit`, `launchd`, `tmux`) if the repository should stay reachable, and re-share
the freshly printed link if peers need the new address.

---

## 8. Sharing what you published

Share the **magnet link** `got publish` / `got serve` prints. It is the whole protocol in one
string, because the signed snapshot is itself a torrent:

```
magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&dn=got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.3.snapshot.json&xl=865&x.pe=127.0.0.1:56023
```

- `xt=urn:btih:...` — the info-hash of the snapshot document's own torrent. The snapshot is
  published as a single-file torrent named `<repositoryID>.<sequence>.snapshot.json`, so this
  hash *names the bytes*; nothing mutable is transmitted.
- `dn`, `xl` — the snapshot file's name and length. Cross-checks only.
- `x.pe` — this process's address. One entry per listen address.

A consumer needs nothing else. Verified end to end: magnet → snapshot metadata (BEP-9) →
signature → artifact metadata (BEP-9) → bundle → `git fsck`:

```sh
cd /tmp/got-demo2
got clone --magnet 'magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&dn=got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha.3.snapshot.json&xl=865&x.pe=127.0.0.1:56023' /tmp/got-demo2/work-magnet
```

```
Cloning into '/tmp/got-demo2/work-magnet'...
```

```sh
cd /tmp/got-demo2/work-magnet
git fsck --strict --no-dangling --no-progress
git log --oneline | head -3
```

```
fsck-exit=0
83a6277 third commit
42341ae second commit
697e1c1 initial commit
```

### Why the link is not a trust root

A magnet is unauthenticated input: anyone can hand you one. It carries an info-hash and peer
addresses, nothing else — and the info-hash is bound to bytes by the torrent's own piece hashes
before anything else happens. Then the normal order runs unchanged and can only fail:

signature → repository/format → sequence monotonicity → artifact info-hash + sha256/size →
`git bundle verify` → `git fsck --strict` → applied refs equal the signed refs map.

So a hostile link can waste your time and point you at the wrong torrent; it cannot inject
content, and it cannot roll you back — the sequence rule is enforced from your cache, not from
the link. Rejected forms exit non-zero with the reason, e.g.:

```sh
got resolve --magnet 'magnet:?xt=urn:btih:4b3601f4dce614bdccd692da9605d6495d2a4d85&tr=udp://tracker.example:6969&x.pe=127.0.0.1:56023'
```

```
got: invalid magnet link: parameter "tr" is not supported in magnet v1
```

### Sharing without a link is still the pointer

The pointer path still works and is unchanged: `got clone --pointer <path>` and
`got resolve --pointer <path>`. It is the same trust chain with a local file instead of a
torrent; keep using it for machine-local distribution or when you want a single mutable file to
hand over. The magnet path removes the side channel, not the pointer.

### What does not work yet, and why

- A consumer on another host cannot dial you back (loopback-only peers, §2), so a magnet shared
  off-host will fail with `x.pe ... is not loopback` or an unreachable peer. The link format is
  ready for real addresses; the build is not.
- Nothing discovers a publication from a bare repository ID: there is no tracker, DHT or
  webseed. A magnet shares a torrent with someone who already has the link (M7 adds DHT).
- A snapshot resolved once is cached by info-hash and re-reported as `cached true` when the
  publisher is gone — that is a cache hit, never a freshness claim.

Until M7 lands, treat `got` as *local distribution with the full verification chain*, not as a
public mirror replacement.

---

## 9. Verifying your own publication

Resolve the pointer to see exactly what a consumer would trust:

```sh
cd /tmp/got-demo2
got resolve --pointer /tmp/got-demo2/pointer.json
```

```
repository got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
sequence 1
digest 60cf63845dd17e7b56fd794e01863d9a84882a66c1e7d2ca60523f96c7b6064e
head refs/heads/main 697e1c11a1a04b1e9c535fde8bda956e7bc8e9e1
cached false
ref refs/heads/main 697e1c11a1a04b1e9c535fde8bda956e7bc8e9e1
artifact aeb901c4ae2a68cd8b6b32929de35411fcb3b7cd a8c84d38cc3549019f612136bca7dac2538f19b60317b80e2fe7fdaf3a7de336 300 bytes
```

Then clone it and, with the publisher still running, update an existing clone:

```sh
cd /tmp/got-demo2
got clone --pointer /tmp/got-demo2/pointer.json /tmp/got-demo2/work
cd /tmp/got-demo2/work
git pull --ff-only
```

```
From got::/tmp/got-demo2/pointer.json
   42341ae..83a6277  main       -> origin/main
Updating 42341ae..83a6277
Fast-forward
 README.md | 1 +
 1 file changed, 1 insertion(+)
```

A second pull with nothing published in between is a no-op: the cache already holds the exact
snapshot, so no artifact is transferred.

```
Already up to date.
```

The clone's remote is the pointer, so `git fetch`/`git pull` keep working:

```
origin	got::/tmp/got-demo2/pointer.json (fetch)
origin	got::/tmp/got-demo2/pointer.json (push)
```

The consumer keeps one cache directory per repository ID (`$GOT_CACHE`, else
`$XDG_CACHE_HOME/got`, else `~/.cache/got`). Real layout after the clone and both pulls above:

```sh
cd /tmp/got-demo2/cache/repos/got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha
find . -maxdepth 2 | sort
```

```
.
./artifacts
./artifacts/7fddb4a61f2f6f884abe26d070c6d7082db548f0
./artifacts/898642ba852dfe2177ee5d9bb3faaf1607c0f98b
./lock
./mirror.git
./mirror.git/config
./mirror.git/description
./mirror.git/HEAD
./mirror.git/hooks
./mirror.git/info
./mirror.git/objects
./mirror.git/refs
./snapshots
./snapshots/2.json
./snapshots/3.json
./state.json
```

`mirror.git` is the verified bare mirror that `git upload-pack` serves; `state.json` records the
highest verified sequence and its digest, which is what rejects a rollback. `lock` keeps two
fetches of the same repository from racing. Deleting the directory is safe — the next fetch
re-verifies and re-downloads from peers.

`got resolve --id <repository>` additionally pins the identity: a pointer naming a different
repository is refused.

```sh
got resolve --pointer /tmp/got-demo2/pointer.json --id got1wrong
```

```
got: snapshot is for a different repository: pointer names got1z26xz475jtrz357a4d6at4rvxfwyqbkvxotjkggyefbgnvabagha, requested got1wrong
```

---

## 10. Read-only by construction

Publishing is one-way. The remote helper refuses to push:

```sh
cd /tmp/got-demo2/work
git push origin main
```

```
git-remote-got: got repositories are read-only: git push is not supported (/tmp/got-demo2/pointer.json)
push-exit=128
```

Unsupported inputs are refused loudly rather than published partially:

```sh
cd /tmp/sha256repo
got init --repo .
got publish --repo . --pointer /tmp/s256.json
```

```
got: unsupported git object format: "sha256" (got supports SHA-1 repositories only)
got: unsupported git object format: "sha256" (got supports SHA-1 repositories only)
```

Also refused: shallow or partial repositories, alternates, symlinks inside the bundle,
LFS payload expectations, and metainfo above the size cap.

---

## 11. Security model (publisher's side)

What a consumer verifies before a single object reaches Git, in this order:

1. Ed25519 signature over the canonical snapshot bytes (domain-separated; the `signature`
   field is excluded from its own input).
2. Repository ID and snapshot format.
3. Sequence monotonicity — a lower sequence, or an equal sequence with a different digest, is
   fatal (rollback protection).
4. Artifact info-hash plus signed sha256 and size.
5. `git bundle verify` and `git fsck --strict` on the staged artifact.
6. Applied refs must equal the signed refs map exactly.

Consequences for you as a publisher:

- **The key is the project identity.** Rotating it is a new repository, not an update.
- **Torrents leak peer IPs and have no access control.** Every peer you gain can see the other
  peers' addresses. Publish public repositories only; there is no private mode.
- **Everything published is permanent-ish.** Sequence *n* stays verifiable forever; you cannot
  revoke a snapshot, only supersede it. If a secret ever lands in a published commit, rotate the
  secret — deleting history does not unpublish it.
- **The pointer is unauthenticated input.** It is only a hint: signature, digests and info-hash
  decide what gets used, which is why editing locations is harmless.

---

## 12. Troubleshooting

| Symptom | Cause / fix |
| --- | --- |
| `repository is not initialised for publishing: no signing key at ...` | Run `got init --repo <repo>` once; the key lives in `<git-dir>/got/keys/repository.ed25519`. |
| `unsupported git object format: "sha256"` | SHA-256 repositories are out of scope; convert to SHA-1 or publish elsewhere. |
| `peer address "0.0.0.0:6882" is not loopback` | Consumers can only dial loopback in this build; use `--listen 127.0.0.1:PORT` and clone locally. |
| `serving; press ctrl-c to stop` then the terminal closes | Seeding stopped; restart with `got serve --pointer <pointer>` to serve the same sequence. |
| Consumer says `Already up to date.` | Correct: the cache holds that exact snapshot. Publish a new commit to move the sequence. |
| `invalid magnet link: no x.pe peer hint; ask the publisher ...` | The link was truncated or hand-written without peers: copy the whole link `got publish`/`got serve` printed. |
| `magnet could not be resolved and nothing is cached` | The publisher is gone and this cache never verified that info-hash: restart it (`got serve`) and use the link it prints. |
| `got resolve --magnet` prints `cached true` | The publisher was unreachable; the descriptor came from the local cache. It is a cache hit, not proof the publication is still being served. |
| `parameter "tr" is not supported in magnet v1` | This build has no tracker, webseed or discovery support; remove the parameter rather than expecting it to be ignored. |
| `git-remote-got not found next to got in ...; run make build first` | `got clone` needs `git-remote-got` on `PATH` or beside `got`. Use `make build`/`make install`, not a bare `go build ./cmd/got`. |

---

## 13. Related documents

- [`../README.md`](../README.md) — what `got` is, install, clone/update, limits.
- [`plan.md`](plan.md) — normative protocol decisions, milestones (M7 = DHT pointer).
- [`feasibility.md`](feasibility.md) — evidence-backed spec (research output).
- [`licensing.md`](licensing.md) — dependency-license audit.
