# Publishing and seeding a repository

This guide is for the person who **publishes** a Git repository and keeps it available:
it covers the one-time key setup, the publish/update/re-seed loop, what `got` writes into
your `.git` directory, what you can and cannot share today, and every error you are likely
to hit. For cloning on the consumer side see [`../README.md`](../README.md#clone-and-update);
for the normative protocol decisions see [`plan.md`](plan.md).

Every command below was run against a real repository and its output is pasted verbatim from
that run (`got v0.1.2`, git 2.56.1, go1.27.4, macOS arm64). The demo repository was created at
`/tmp/got-demo2/demo` with a pointer at `/tmp/got-demo2/pointer.json`; substitute your own
paths. Commands appear exactly as executed, so `/tmp/...` paths show up in both command and
output.

---

## 1. What a publication is

One publication produces four things, in this order:

| Object | Mutable? | What it is |
| --- | --- | --- |
| **bundle** | no | A single-file `git bundle` of `refs/heads/*` + `refs/tags/*`, built in a staging dir. |
| **torrent** | no | v1 metainfo for that bundle; its info-hash never changes. |
| **snapshot** | no | Signed JSON: repository ID, sequence, refs map, artifact info-hash + sha256 + size. |
| **pointer** | **yes** | Names the newest snapshot plus the peers currently seeding it. |

Freshness is the snapshot **sequence**, never a timestamp. Every publish that finds a new
commit produces sequence *n+1*, a new info-hash, and rewrites the pointer last — after the
artifact is already hashed and seeding. Seeding is what makes the bytes reachable: `got
publish` and `got serve` stay in the foreground until you press ctrl-c.

---

## 2. Before you start

```sh
go version    # go1.27.4
git --version # git version 2.56.1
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
files are visible at the same paths). Cross-machine swarms need milestone M7 (BEP-44/46 DHT
pointer + non-loopback dialing); see [`plan.md`](plan.md) §milestones. Do not announce a
public swarm that this build cannot serve.

---

## 3. One-time: create the repository identity

```sh
cd /tmp/got-demo/demo
got init --repo .
```

```
repository got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa
key /private/tmp/got-demo/demo/.git/got/keys/repository.ed25519
```

The repository ID is `got1` + lowercase base32 (no padding) of the raw 32-byte Ed25519 public
key. It is the identity consumers pin: **if you lose `.git/got/keys/repository.ed25519`, the
project is a different repository** and existing consumers will refuse the new snapshots. Back
the key up like any other signing key; never commit it.

`got init` is idempotent-safe. Publishing without a key fails instead of minting one silently:

```sh
cd /tmp/nokey
got publish --repo . --pointer /tmp/nokey.json
```

```
got: repository is not initialised for publishing: no signing key at /private/tmp/nokey/.git/got/keys/repository.ed25519
```

---

## 4. First publication

```sh
cd /tmp/got-demo2
got publish --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

Output pasted verbatim:

```
repository got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa
sequence 1
infohash c38d7244c528f5d97f9461bc3918f21187e86978
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:54802]
serving; press ctrl-c to stop
```

Reading it:

- `sequence 1` — first publication of this repository. Consumers reject anything that does not
  move the sequence forward.
- `infohash` — the torrent info-hash of the bundle artifact. Immutable; sequence 2 gets a new one.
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
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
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
.git/got/staging
.git/got/staging/1
.git/got/staging/1/.torrent.db
.git/got/staging/1/got-1.bundle
.git/got/staging/1/got-1.bundle.torrent
.git/got/staging/2
.git/got/staging/2/.torrent.db
.git/got/staging/2/got-2.bundle
.git/got/staging/2/got-2.bundle.torrent
.git/got/state.json
```

- `keys/` — the Ed25519 repository key (mode 0600). Back it up; never commit it.
- `snapshots/<sequence>.json` — the signed snapshot of each publication. Immutable.
- `staging/<sequence>/` — the bundle, its metainfo, and the torrent client's data dir.
- `state.json` — the publisher's highest published sequence and digests. Do not hand-edit.

These files are *not* published as a directory: only the bundle inside `staging/<sequence>/`
is turned into a torrent.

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
repository got1dxy6zo45ewhdfw5qzipj3zsbllr5hhjogwolsux7qlscbxmgbqia
sequence 2
infohash 66e3f011a5b30f7d5e2663261e183a03e10a67b6
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:54805]
serving; press ctrl-c to stop
```

Same repository ID, sequence +1, different info-hash. Consumers that already have sequence 1
fast-forward; see §9. The pointer is rewritten only after the new artifact is staged, hashed
and seeding, so an interrupted publish leaves the previous pointer intact.

---

## 7. Re-seeding after a restart

`got serve` re-seeds the **last** publication without minting a new sequence — same snapshot,
same info-hash, new listen address:

```sh
cd /tmp/got-demo2
got serve --repo demo --pointer /tmp/got-demo2/pointer.json --listen 127.0.0.1:0
```

```
repository got1dxy6zo45ewhdfw5qzipj3zsbllr5hhjogwolsux7qlscbxmgbqia
sequence 2
infohash 66e3f011a5b30f7d5e2663261e183a03e10a67b6
pointer /tmp/got-demo2/pointer.json
seeders [127.0.0.1:54808]
serving; press ctrl-c to stop
```

Note the address changed (`54808` vs `54805`): the pointer is refreshed with the new seeder
list, which is exactly why the pointer is the only mutable object. Keep seeding in a
supervisor (`systemd`, `runit`, `launchd`, `tmux`) if the repository should stay reachable.

---

## 8. Sharing what you published

`got resolve` and `got clone` read a pointer from the local filesystem (`internal/pointer`
`file` resolver). There is no HTTP or DHT resolver in this build yet, so "sharing" means making
three files reachable to the consumer:

1. the pointer (e.g. `/srv/got/myrepo.json`),
2. the snapshot it names (`<git-dir>/got/snapshots/<sequence>.json`),
3. the artifact metainfo it names (`<git-dir>/got/staging/<sequence>/got-<sequence>.bundle.torrent`).

Locations inside the pointer are **hints only**: the signed snapshot, the signed sha256/size,
and the info-hash stay authoritative, so a hostile pointer cannot inject content. Relative
locations are resolved against the pointer's directory and may not escape it; absolute
locations are allowed because a local pointer may legitimately reference the state tree. A
portable share directory works — copy the three files next to each other and make the paths
relative. Verified — the directory holds exactly those three files:

```sh
cd /tmp/got-demo
ls share
got resolve --pointer share/pointer.json
```

```
artifact.torrent  pointer.json  snapshot.json
repository got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa
sequence 2
digest 53fcc353aa4aac53a32821ebbe224e2d09a52cf02064f432f6bacb43b0906bbb
head refs/heads/main 716dbd2bf022b0f2c3435ad32823bea779c12233
ref refs/heads/main 716dbd2bf022b0f2c3435ad32823bea779c12233
artifact ef7cce73c3414c47d2d389171414c5f0a2bff538 b102f5a533c662417d695fea13078cfd5507fc9844a779abbe5181cba09c9a19 516 bytes
```

Even with the paths rewritten, the snapshot above still verifies against its Ed25519 signature
and its recorded sha256 — rewriting locations cannot change what gets applied.

**What does not work yet, and why:**

- A consumer on another host cannot dial you back (loopback-only peers, §2).
- Nothing discovers the pointer automatically; there is no tracker, DHT or webseed.

Until M7 lands, treat `got` as *local distribution with the full verification chain*, not as a
public mirror replacement.

---

## 9. Verifying your own publication

Resolve the pointer to see exactly what a consumer would trust:

```sh
cd /tmp/got-demo
got resolve --pointer /tmp/got-demo/pointer.json
```

```
repository got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa
sequence 1
digest 9c8e4be619eeb47596f2e42c158a76f1b147383d101f1c34f8bf136f949a58bd
head refs/heads/main fb5bf3a52922db99b5bcf6c202cd646aa658a97e
ref refs/heads/main fb5bf3a52922db99b5bcf6c202cd646aa658a97e
artifact a7367c990eadad7edd66ab4494026c00254f165b f66d4e3a08f856dcebdc981a5b1e367031b8ddf2d3b03e8cc77158f2f4ec7bcb 293 bytes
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
   a848f20..6fff8a9  main       -> origin/main
Updating a848f20..6fff8a9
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
cd ~/.cache/got/repos/got1dxy6zo45ewhdfw5qzipj3zsbllr5hhjogwolsux7qlscbxmgbqia
find . -maxdepth 2 | sort
```

```
.
./artifacts
./artifacts/66e3f011a5b30f7d5e2663261e183a03e10a67b6
./artifacts/c38d7244c528f5d97f9461bc3918f21187e86978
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
./snapshots/1.json
./snapshots/2.json
./state.json
```

`mirror.git` is the verified bare mirror that `git upload-pack` serves; `state.json` records the
highest verified sequence and its digest, which is what rejects a rollback. `lock` keeps two
fetches of the same repository from racing. Deleting the directory is safe — the next fetch
re-verifies and re-downloads from peers.

`got resolve --id <repository>` additionally pins the identity: a pointer naming a different
repository is refused.

```sh
got resolve --pointer /tmp/got-demo/share/pointer.json --id got1wrong
```

```
got: snapshot is for a different repository: pointer names got1f6q4gvx4eq56cmxnbzdx5lcsnwpltf7k7j32d7cnm6yqi5czm7qa, requested got1wrong
```

---

## 10. Read-only by construction

Publishing is one-way. The remote helper refuses to push:

```sh
cd /tmp/got-demo/clone1
git push origin HEAD:refs/heads/main
```

```
git-remote-got: got repositories are read-only: git push is not supported (/tmp/got-demo/pointer.json)
push exit=128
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
| `git-remote-got not found next to got in ...; run make build first` | `got clone` needs `git-remote-got` on `PATH` or beside `got`. Use `make build`/`make install`, not a bare `go build ./cmd/got`. |

---

## 13. Related documents

- [`../README.md`](../README.md) — what `got` is, install, clone/update, limits.
- [`plan.md`](plan.md) — normative protocol decisions, milestones (M7 = DHT pointer).
- [`feasibility.md`](feasibility.md) — evidence-backed spec (research output).
- [`licensing.md`](licensing.md) — dependency-license audit.
