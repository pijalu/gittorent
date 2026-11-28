---
name: got
description: >
  Drive `got` — Git Over Torrent — from an agent: publish a Git repository as a signed
  snapshot seeded over BitTorrent, clone/verify it again, and run the everyday Git
  vocabulary with no `git` binary on PATH. Covers the command map, the flags that bite,
  the output fields to parse, and the failure modes with their meaning.
when_to_use: >
  When the task involves distributing, mirroring, archiving or transferring a Git
  repository without a hosting server, or when a machine has no usable `git` but must
  still init/commit/log/branch and publish or fetch a repository. Also when inspecting a
  `got` publication (pointer file, magnet link, `got1…` repository ID) or debugging a
  failed `got publish`/`clone`/`resolve`.
---

`got` publishes a Git repository once and lets everyone clone it from each other over
BitTorrent. Two binaries, one protocol: `got` (CLI, and an all-in-one Git client) and
`git-remote-got` (the Git remote helper that `git clone got://…` drives). Everything a
consumer accepts is verified: Ed25519 signature → repository ID → sequence monotonicity →
chunk info-hash + sha256/size → `git index-pack` + `git fsck --strict` → applied refs equal
the signed refs map.

Two hard limits, always worth stating before you start:

- **Read-only.** There is no push. `got` distributes published snapshots; it is not a forge.
- **Public.** Torrents expose peer addresses and have no access control. Loopback peer
  addresses only in this build, so a publication is consumable on the publishing machine.

## 1. Confirm what you have

```sh
got version                        # e.g. got v0.1.2
got help                           # command list
got help publish                   # synopsis, notes, every flag — the manual is in the binary
```

Both binaries must exist; `got clone` looks for `git-remote-got` **next to `got`** first and
falls back to `PATH`. If a clone fails with `exec: "git-remote-got": executable file not found`,
that is the cause, not the repository.

Keep the cache explicit in anything you script: `export GOT_CACHE=/tmp/got-cache` (default is
`$XDG_CACHE_HOME/got`, else `~/.cache/got`).

## 2. Command map

| goal | command |
| --- | --- |
| create a repository + signing key | `got init --user "Name <email>"` (`--branch`, `--bare`) |
| local Git, no `git` needed | `got add .` · `got commit -m "msg"` (also `-a`, `--amend`) · `got status` · `got log --oneline` · `got diff [--cached] [FROM TO]` · `got show REV` · `got branch` · `got checkout` · `got switch -c NAME` · `got merge NAME` (fast-forward only) · `got tag -m "msg" NAME` · `got remote add origin URL` |
| publish + seed | `got publish --repo PATH --pointer P.json` |
| re-seed the last publication | `got serve --repo PATH --pointer P.json` |
| serve everything in a cache | `got seed --cache DIR` |
| clone from a locator | `got clone --pointer P.json DIR` · `got clone --magnet 'magnet:?xt=…' DIR` · `got clone --id got1… DIR` |
| inspect what a consumer would trust | `got resolve --pointer P.json [--id got1…]` |

Discovery flags on `publish`/`serve`/`seed`/`resolve`/`clone`: `--offline` (no network
discovery), `--no-announce` (seed silently), `--bootstrap NODES` (private DHT),
`--peer ADDRS` (dial hints for bytes; it does not replace the snapshot locator).

## 3. The publish → clone loop

`got publish` and `got serve` stay in the **foreground**: that process is the swarm. Run them
as a background process and wait for the `serving; press ctrl-c to stop` line before cloning,
then stop them when done.

```sh
export GOT_CACHE=/tmp/demo-cache
mkdir -p /tmp/demo/src && cd /tmp/demo/src

got init --user "You <you@example.com>"        # prints: repository got1…, key …
printf '# hello\n' > README.md
got add README.md && got commit -m "first commit"

got publish --offline --pointer /tmp/demo/pointer.json &   # --offline: no DHT chatter in tests
# wait for "serving" in the output, then:
got clone --pointer /tmp/demo/pointer.json /tmp/demo/copy
git -C /tmp/demo/copy log --oneline            # proves the clone is a real repository
```

Then move the repository forward: commit in the source, `got publish` again (the `sequence`
increments), and `git pull --ff-only` in the clone. Never edit the clone to test an update —
the update must come from a new publication.

## 4. Output fields to parse

`got publish` / `got serve` print `key value` lines:

```
repository got1wo5bib4ivplrie3wvqbluzgplqpnbric55eotuhrr3zokohxkceq
sequence 2
chunks 1 (new 1, already staged 0)
infohash 1bde626693733e52a249568d9b22ba5cfb3d11c0
magnet magnet:?xt=urn:btih:1bde…&dn=got1….2.snapshot.json&xl=863&x.pe=127.0.0.1:49645
pointer /tmp/demo/pointer.json
seeders [127.0.0.1:49645]
serving; press ctrl-c to stop
```

- `repository` — the identity consumers pin; it never changes for a repository.
- `sequence` — freshness. Monotonic. A consumer refuses a lower one (rollback).
- `infohash` + `magnet` — the address of the **signed snapshot document's own torrent**; this
  is what you share. `x.pe` carries the seeder addresses.
- `pointer` — local convenience file, rewritten on every publication.

`got resolve` prints what verification produced: `repository`, `sequence`, `digest`, `head`,
`cached`, then one `ref` line per ref and one `artifact <infohash> <sha256> <size>` line per
chunk. Use `cached true` to tell "the publisher answered" from "this cache answered".

## 5. Failure modes and what they mean

| output | meaning / what to do |
| --- | --- |
| `flag provided but not defined: -am` | Go flag syntax: `got commit -a -m "msg"`, never combined short flags |
| `got: dht item not published: no dht node reachable … configure GOT_DHT_BOOTSTRAP` | a warning, not a failure: the snapshot is published and seeded, only name lookup is unavailable. Use `--offline` to silence it, or publish the pointer/magnet instead |
| `git-remote-got: no dht item found for repository …` | `--id` needs the DHT record; `--peer` cannot supply it. Ask the publisher for a pointer or a magnet |
| `no peers available for torrent: timed out transferring artifact` (with the remedy appended) | nobody served the bytes. A clone with no reachable seeder **waits** for its timeout instead of failing fast, so run `got serve --pointer …` on the publishing machine first; it re-seeds the same sequence without minting a new one |
| `no peers available for torrent: no peers supplied for … and no discovery source` | the locator carried no peer hint and discovery is off: pass `--peer ADDRS`, use a magnet with `x.pe`, or drop `--offline` |
| `got: snapshot is for a different repository: …` | you pinned the wrong `got1…` id with `--id` |
| rollback / `ErrRollback` | the pointer points at an older sequence than this cache verified; that is the attack the state file stops. Do not delete `state.json` to "fix" it |
| `invalid magnet link: parameter "tr" is not supported in magnet v1` | magnets are strict: `xt` (one `urn:btih`) plus `x.pe`; trackers/webseeds are refused, not ignored |
| key permission error (`require 0600`) | the repository key is group/world readable; `chmod 600 .git/got/keys/repository.ed25519` (unix only) |
| `Error: Process cannot access the file … .torrent.db` on Windows | a previous `got` process still holds the cache; let it exit, don't delete the file |

## 6. Reporting a result

Before you claim success, check the artifacts rather than the exit code alone:

```sh
got resolve --pointer P.json            # sequence + head you expect, cached false|true
git -C DIR fsck --strict --no-dangling --no-progress   # silent == clean
git -C DIR rev-parse HEAD               # equals the head `got resolve` printed
```

Say explicitly which locator was used, the `sequence`, and whether a seeder was running —
"published and cloned" without a live seeder only proves the local cache.

## 7. Deeper documentation

- `docs/concepts.md` — snapshots, chunks, locators, cache layout, verification order, security.
- `docs/seeding.md` — the full publisher guide: keys, state tree, re-seeding, troubleshooting.
- `docs/platforms.md` — macOS/Linux/Windows support and per-target test status.
- `docs/decentralization.md` — why there is no server, and what that costs.
- `docs/plan.md` — normative decisions (schema, verification order, milestones).
