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
  `got` publication (pointer file, magnet link, `got2…` repository ID) or debugging a
  failed `got publish`/`clone`/`resolve`.
---

`got` publishes a Git repository once and lets everyone clone it from each other over
BitTorrent. Two binaries, one protocol: `got` (CLI, and an all-in-one Git client) and
`git-remote-got` (the Git remote helper that `git clone got://…` drives). Everything a
consumer accepts is verified: ML-DSA-87 signature + got2 key commitment → repository ID → sequence monotonicity →
chunk info-hash + sha256/size → `git index-pack` + `git fsck --strict` → applied refs equal
the signed refs map.

Two hard limits, always worth stating before you start:

- **Writes are keyed.** The swarm itself is read-only: a push (`got push`, or `git push` against a
  `got::` remote) authenticates with the repository's signing key and publishes through the
  seeding daemon — there is no anonymous write path, and a stranger gets a read-only refusal.
  `got` is not a forge.
- **Public.** Torrents expose peer addresses and have no access control. Peer hints are
  dialable addresses (LAN, WAN or DNS name), so a publication is reachable wherever the
  announced address is reachable.

## 1. Confirm what you have

```sh
got version                        # e.g. got v0.1.2 from a release; v0.1.2-137-g9b3762f from a checkout build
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
| create a repository + signing key pair | `got init --user "Name <email>"` (`--branch`, `--bare`) |
| migrate an existing got1 identity explicitly | `got init --post-quantum` — retains the Ed25519 discovery key, adds ML-DSA-87, keeps the legacy recovery file and continues the sequence under a new got2 ID that must be shared |
| local Git, no `git` needed | `got add .` · `got commit -m "msg"` (also `-a`, `--amend`) · `got status` · `got log --oneline` · `got diff [--cached] [FROM TO]` · `got show REV` · `got branch` · `got checkout` · `got switch -c NAME` · `got merge NAME` (fast-forward when possible, else a three-way merge commit; a path changed on both sides is refused — got merges whole files, not lines) · `got rebase [UPSTREAM]` (replay your commits onto an upstream tip; authors kept) · `got tag -m "msg" NAME` · `got remote add origin URL` |
| fork workflow: track an upstream, publish your own | `got clone <upstream locator> fork/` · `got init --user "You <you@example.com>"` (gives the fork its own key and repository id) · commit · `got publish` — the fork serves its own chain; `got pull` keeps tracking the upstream. When they diverge, `got pull` refuses and names the two remedies: `got pull --merge` (a merge commit; existing clients keep fast-forwarding) or `got rebase` (your commits replayed onto the snapshot tip it recorded as `refs/remotes/origin/<branch>` — a rebase rewrites your public ref and strands clones made before it; publish warns you) |
| publish + seed | `got publish --repo PATH --pointer P.json` (`--torrent OUT.torrent` also writes the publication as a torrent file) |
| re-seed every recorded publication | `got serve --repo PATH --pointer P.json` |
| serve everything in a cache | `got seed --cache DIR` |
| keep seeding past the terminal | `got daemon start` · `got daemon status [--json]` · `got daemon statistics [--json]` · `got daemon stop` · `got daemon repo add PATH\|list\|show ID\|remove ID\|rescan` — `init`/`clone`/`pull`/`publish`/`serve`/`seed` start it automatically once per user; `GOT_NO_DAEMON=1` or `--no-daemon` bypasses it; `GOT_DAEMON_STATE_DIR=DIR` isolates a second profile (its own registry, socket, log). All state is plain JSON files, no database |
| clone from a locator | `got clone gotp2:… DIR` · `got clone --pointer P.json DIR` · `got clone 'magnet:?xt=…' DIR` · `got clone --torrent REPO.torrent DIR` · `got clone --id got2… DIR` · `got clone P.json DIR` (an existing file is always read as a file, even one named `got2…`) |
| hand a repository over as a file | `got publish --torrent repo.torrent` then send `repo.torrent`; a clone records the magnet link inside it as the origin |
| hand a repository to a human | print the `share gotp2:…` line (`got publish`/`got serve` print it); it is ~160 characters and pastes into a chat unedited |
| inspect what a consumer would trust | `got resolve --pointer P.json` · `got resolve --packed gotp2:…` · `got resolve --torrent REPO.torrent` · `got resolve --id got2…` |
| push a commit into a published repository | `got push` — runs `git push` against the repository's own pointer remote (`got::<path>/pointer.json`); needs `git` ≥ 2.40 on PATH **and** on the daemon host, and a daemon that holds the signing key. Set the pointer remote first: `git remote set-url origin got::<path>/pointer.json` |

Discovery flags on `publish`/`serve`/`seed`/`resolve`/`clone`: `--offline` (no network
discovery), `--no-announce` (seed silently), `--bootstrap NODES` (private DHT),
`--peer ADDRS` (dial hints for bytes; it does not replace the snapshot locator).

Serving scope: `got seed` serves everything in the cache on purpose, and a fetch that answers
from a cache that already holds the publication (`got clone`/`got pull`/`git fetch` re-run) holds
and announces every torrent that shared chunk cache describes — chunks of other repositories
included — for as long as the command runs. A fresh download holds only the chunks of the
snapshot it verified. Give a command its own `--cache`/`GOT_CACHE` directory if a pull of one
repository should not advertise the rest of the cache.

## 3. The publish → clone loop

`got publish` and `got serve` seed in the **foreground** while they run; on ctrl-c the daemon
takes the swarm over, so the publication keeps seeding after the script exits. Start it by hand
(`got daemon start`) to keep seeding past the terminal, or export `GOT_NO_DAEMON=1` for runs that
must not touch it (CI, hermetic tests). Wait for the `serving; press ctrl-c to stop` line before
cloning.

```sh
export GOT_CACHE=/tmp/demo-cache
mkdir -p /tmp/demo/src && cd /tmp/demo/src

got init --user "You <you@example.com>"        # prints: repository got2…, key …repository.mldsa87.pem
printf '# hello\n' > README.md
got add README.md && got commit -m "first commit"

got publish --offline --pointer /tmp/demo/pointer.json &   # --offline: no DHT chatter in tests
# wait for "serving" in the output, then:
got clone --pointer /tmp/demo/pointer.json /tmp/demo/copy
git -C /tmp/demo/copy log --oneline            # proves the clone is a real repository
```

To exercise the sharing path a user actually takes, read the `share gotp2:…` line out of the
publish output and clone from that string alone — it is the whole address of the repository, and
no file has to travel with it:

```sh
share=$(got publish --repo /tmp/demo/src --pointer /tmp/demo/pointer.json | sed -n 's/^share //p')
got clone "$share" /tmp/demo/shared-copy
```

Then move the repository forward: commit in the source, `got publish` again (the `sequence`
increments), and `git pull --ff-only` in the clone. Never edit the clone to test an update —
the update must come from a new publication.

## 4. Output fields to parse

`got publish` / `got serve` print `key value` lines:

```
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

- `share` — a packed link (`gotp2:…`, ~160 characters): repository identity payload, pinned sequence, snapshot
  info-hash and peers, base64url-encoded. This is the line to give a human. It pins one
  publication, so it is dead when its peers are; ask for a fresh one after re-seeding.
  A clone made from it records `got::follow:gotp2:…` as `origin`, so the *next* `got pull` or
  `git pull` follows the newest publication and falls back to the pin when the name cannot be
  resolved. `got pull --follow` does the same for a locator you type yourself.
- `repository` — the got2 identity consumers pin. It changes only through explicit migration or another deliberate key rotation; share the new ID afterward.
- `sequence` — freshness. Monotonic. A consumer refuses a lower one (rollback).
- `infohash` + `magnet` — the address of the **signed snapshot document's own torrent**; the
  longer form of the same locator. `x.pe` carries the seeder addresses and is optional: a link
  with only `xt` resolves through DHT discovery (needs `GOT_DHT=on`; refused with the remedy
  when discovery is off), so it keeps working after the publisher's address changes.
- `pointer` — local convenience file, rewritten on every publication. It names paths on this
  machine, so it is not shareable off-host; use the `share` line for that.
- `publications` — printed when `got serve` re-seeds more than the newest publication: the
  sequences now being served, oldest first (e.g. `publications [1 2]`). Old magnet links come
  back to life — serve holds their torrents and re-announces them.

`got resolve` prints what verification produced: `repository`, `sequence`, `digest`, `head`,
`cached`, then one `ref` line per ref and one `artifact <infohash> <sha256> <size>` line per
chunk. Use `cached true` to tell "this cache answered" from "the publisher answered": for a
pointer file that is reachability, and for a magnet or `gotp2:` link (which pin one publication,
so a cached copy *is* the named bytes) it only means the bytes were already verified locally.

## 5. Failure modes and what they mean

| output | meaning / what to do |
| --- | --- |
| `flag provided but not defined: -am` | Go flag syntax: `got commit -a -m "msg"`, never combined short flags |
| `got: dht item not published: no dht node reachable … configure GOT_DHT_BOOTSTRAP` | a warning, not a failure: the snapshot is published and seeded, only name lookup is unavailable. Use `--offline` to silence it, or publish the pointer/magnet instead |
| `git-remote-got: no dht item found for repository …` | `--id` needs the DHT record; `--peer` cannot supply it. Ask the publisher for a pointer or a magnet |
| `no peers available for torrent: timed out transferring artifact` (with the remedy appended) | nobody served the bytes. A clone with no reachable seeder **waits** for its timeout instead of failing fast, so run `got serve --pointer …` on the publishing machine first; it re-seeds the same sequence without minting a new one. Large publications over slow peers that legitimately exceed the 10-minute helper bound: export `GOT_FETCH_TIMEOUT=1h30m` before `git fetch` (a Go duration, plain seconds also accepted) |
| `no peers available for torrent: no peers supplied for … and no discovery source` | the locator carried no peer hint and discovery is off: pass `--peer ADDRS`, drop `--offline`, or use a locator that names its swarm (a `got2…` name, or a bare magnet) |
| `dht discovery is disabled: the locator names no peers and discovery is off …` | a magnet with no `x.pe` needs discovery to find its swarm: set `GOT_DHT=on` (+ `GOT_DHT_BOOTSTRAP` for a private swarm), pass `--peer ADDR`, or use the whole link `got serve` prints |
| `got: snapshot is for a different repository: …` | you pinned the wrong `got2…` id with `--id` |
| rollback / `ErrRollback` | the pointer points at an older sequence than this cache verified; that is the attack the state file stops. Do not delete `state.json` to "fix" it |
| `legacy Ed25519 snapshot authentication is disabled` | got1/v1 fetch is migration-only: set `GOT_ALLOW_LEGACY_ED25519=1` explicitly, then migrate the publisher with `got init --post-quantum`; never treat this as a verification-failure fallback |
| `post-quantum repository migration required` | the publisher still has only a got1 key: run `got init --post-quantum`; ordinary init and publication never rotate it silently |
| `invalid packed link: …` | the `gotp2:` (or legacy `gotp1:`) line was truncated or altered in transit (a chat client that "fixes" the text, an ellipsis). Ask for the line again; base64 is not resilient to edits |
| `peer address "0.0.0.0:6882" is not dialable` | the link carries a wildcard bind address, which names no machine. The publisher needs a routable listen address or an up address; nothing a consumer can do |
| key permission error (`require 0600`) | the repository key is group/world readable; `chmod 600 .git/got/keys/repository.mldsa87.pem` (unix only) |
| `git push needs a running daemon with the repository registered: no daemon policy; …` | no daemon answered at the state root (or `GOT_NO_DAEMON=1` is set): `got daemon start`, make sure the repository is registered — `init`/`publish`/`serve` register automatically — then push again |
| `rpc error … remote is read-only: the daemon serving this pointer does not accept pushes` | the daemon you reached does not hold this repository's writable registration with the signing key. Push through the daemon on the machine that holds the key |
| `git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json …` | the origin is a pin (`follow:…`) or another locator; pushes read the pointer file. `git remote set-url origin got::<path>/pointer.json`, then push |
| `receive-pack requires canonical git; this host has only the built-in engine` | the daemon host has no git ≥ 2.40; push is the one flow that needs git on both ends |
| `got daemon repo add` refuses a path | `path is not a got repository or cache source` — it registers git repositories with `got` records and cache roots, not arbitrary directories; `<id> already registered from <path>` means it is already in the registry — `got daemon repo list` shows what it holds |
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
- `docs/seeding.md` — the full publisher guide: keys, state tree, the daemon that outlives your
  terminal (§7b), pushing through the daemon, re-seeding, troubleshooting.
- `docs/git.md` — plain-git consumption and the keyed push path with every refusal.
- `docs/platforms.md` — macOS/Linux/Windows support and per-target test status.
- `docs/decentralization.md` — why there is no server, and what that costs.
- `plan/daemon.md` — the daemon design: registry, JSON state, keyed push, prune coordination.
- `docs/plan.md` — normative decisions (schema, verification order, milestones).
