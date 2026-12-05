# How `got` works

This is the deep dive behind the [README](../README.md): what a publication is made of, what a
consumer checks before it trusts anything, where the cache lives, and what the security model
actually rests on. It stays at the level a user or an integrator needs; the normative decisions
(schema, canonical encoding, exact verification order) live in [`plan.md`](plan.md), and the
publisher's step-by-step guide is [`seeding.md`](seeding.md), and using a publication from plain
Git rather than the `got` CLI is [`git.md`](git.md).

> **Terminal provenance:** `console` blocks are historical protocol-v1 captures retained to explain
> locator and cache behavior. They are not represented as current-build output. See the
> [real terminal recording](quickstart-transcript.md) for current named executions.

## The two sides

```
publisher:  plan objects → chunk packs → verify → torrent per chunk → sign snapshot
            → snapshot torrent → seed all → pointer + magnet link
consumer:   pointer | magnet | name → verify signature → download missing chunks → verify
            → index-pack → mirror → upload-pack
```

One publication writes:

- **chunk files** — self-contained Git packs, one torrent each, named after the SHA-256 of their
  bytes, built from an explicit ref allowlist in a staging directory (the live `.git` directory is
  never published);
- **torrent metainfo** per chunk;
- a **signed snapshot** naming the repository ID, a monotonic `sequence`, the refs map and each
  chunk's info-hash, sha256 and size;
- a **separate torrent whose only content is that snapshot document**, which is what makes a
  magnet link possible: the info-hash of the snapshot's own bytes is the whole locator;
- the single mutable **pointer**, rewritten last — after the artifacts are staged, hashed and
  seeding — so an interrupted publish leaves the previous pointer intact.

Consumers apply the snapshot to a verified bare mirror and serve that mirror to
`git upload-pack` through `cmd/git-remote-got`, which is why clones and pulls behave like any
other remote.

## Identity

`got init` creates two independent keys per repository: an ML-DSA-87 key that authenticates
snapshots and an Ed25519 key used only for BEP-44 discovery routing. The PKCS#8 key pair lives at
`<git-dir>/got/keys/repository.mldsa87.pem` (mode `0600`). Its public name is `got1` plus lowercase
base32 of the 32-byte discovery public key followed by the 48-byte SHA-384 digest of the ML-DSA-87
public key (132 characters total). Every signed snapshot carries the ML-DSA-87 public key; the
consumer checks both its signature and its digest against that ID. Discovery can therefore locate
content, but cannot authenticate it.

Losing the key pair loses the identity — consumers reject snapshots signed by a different
repository ID. Never commit it; it is inside `.git`, not in the working tree.

There is no legacy repository-authentication mode: format 1, got1 identities and gotp1 links
always require ML-DSA-87. A lost key pair cannot be recovered or migrated; a deliberate new key
pair creates a new repository ID that must be shared.

## Chunks, and why forks are cheap

A chunk's name is the SHA-256 of its bytes, so **identical objects always produce the same
torrent and the same info-hash**, whatever repository they appear in. Publishing a fork therefore
re-publishes only the chunks it actually added, and a peer that holds only the upstream's chunks
can still serve most of a fork's clone.

One caveat, stated in [`plan.md`](plan.md): pack bytes are deterministic per engine, not
across engines. The same objects packed by canonical `git` and by the built-in go-git engine are
both valid packs but produce different chunk names, so a publication's chunks depend on the engine
that built it. That is safe — the snapshot signs the digests it produced — and it is proven safe,
not assumed: tests make each engine index, verify and read the other's pack, and a publisher with
no `git` installed is exercised end to end in the suite. The one practical consequence that
remains: a fork seeds its upstream's chunks only when it publishes with the same engine.

## Locators: packed link, pointer, magnet, torrent file, name

| locator | what it is | why you would use it |
| --- | --- | --- |
| **packed link** | `gotp1:…`, ~160 characters: got1 identity payload, sequence, snapshot info-hash, peers | sharing in a chat message; it survives a paste unedited |
| **pointer file** | a small JSON file naming the newest snapshot and the peers serving it | local convenience, CI, a hand-off that is not public |
| **magnet link** | `magnet:?xt=urn:btih:…` — the info-hash of the signed snapshot torrent, with optional `x.pe` peer hints | self-contained sharing; nothing mutable is transmitted |
| **torrent file** | `…torrent` — the standard BitTorrent document for the snapshot torrent, with the publisher's addresses under `nodes` | a file can travel where a message cannot: an attachment, a USB stick, a download directory, a script |
| **repository name** | `got1…`, resolved through a BEP-44 DHT item signed by the discovery key | discovery with no link at all |

All five are **hints, never trust roots**. A locator decides *where* bytes are; the signature and
the signed digests decide *what* they are. A hostile pointer, magnet, torrent file or packed link
can therefore only make a client fetch bytes that fail verification.

### What a shareable link is made of

A publication has four facts a remote consumer cannot derive: the repository identity payload,
the pinned sequence (1-9 bytes), the snapshot info-hash (20 bytes) and the peers to ask (7 bytes
each for an IPv4 address and port). Gotp1 carries the 80-byte got1 payload, so the common one-peer
form is about 160 characters after binary packing and base64url encoding. Other prefixes, payload
lengths and wire-format versions are rejected.

A pointer file is not portable in the first place — its `snapshot` and `artifacts` entries name
paths on the publishing machine. The packed link carries identity and digests instead of paths,
which is compact and correct off-host. The one thing it omits, the artifact list, is in the signed
snapshot, so it is fetched, not trusted.

A packed link expands to a magnet link internally, so a consumer runs the magnet path — one
verification pipeline, not two. Its sequence is pinned in the snapshot torrent's name
(`<repoID>.<sequence>.snapshot.json`), which is why a packed link refuses a different publication
while a bare repository name follows the newest one.

### Following, without giving up the pin

Both behaviours are right, at different moments: a shared link must clone *exactly* the publication
that was shared, and the same clone must pick up later publications when it pulls. Got records both
by writing a marker into `origin`:

```console
$ got clone gotp1:AeqHMaPUCGI1CIrIsrSwAVGOJJ8zp-dl4sfx4_fjkSmVyZ1k0G-VxlZmE1MM7djk_BnbuAG9Y65bnxWXJaDtJCQ_6Y4Rf6mZJCUBlH8LJwJXAR1V1ICUBnzL147GlabBd2XsM5O8AQR_AAABz2c /tmp/got-v1-docs.Q2zIWL/literal-copy
Cloning into '/tmp/got-v1-docs.Q2zIWL/literal-copy'...
remote origin got::follow:gotp1:AeqHMaPUCGI1CIrIsrSwAVGOJJ8zp-dl4sfx4_fjkSmVyZ1k0G-VxlZmE1MM7djk_BnbuAG9Y65bnxWXJaDtJCQ_6Y4Rf6mZJCUBlH8LJwJXAR1V1ICUBnzL147GlabBd2XsM5O8AQR_AAABz2c
$ git -C /tmp/got-v1-docs.Q2zIWL/literal-copy config --get remote.origin.url
got::follow:gotp1:AeqHMaPUCGI1CIrIsrSwAVGOJJ8zp-dl4sfx4_fjkSmVyZ1k0G-VxlZmE1MM7djk_BnbuAG9Y65bnxWXJaDtJCQ_6Y4Rf6mZJCUBlH8LJwJXAR1V1ICUBnzL147GlabBd2XsM5O8AQR_AAABz2c
```

The clone used the pin, so the checkout is the shared state. A later `got pull` or `git pull` reads
`follow:`, asks the DHT for `<repoID>`'s newest snapshot, and — this is the part that makes it work
on a LAN — carries the link's peer hints into that lookup, because the DHT can only advertise the
address it sees from outside. If the name cannot be answered (offline, publisher unreachable) the
pinned publication answers from the cache and the pull says so. Following is an improvement over
the pin, never a requirement, so no locator form is made mandatory.

`got pull --follow` applies the same behaviour to a locator you typed, and the printed remedy for an
old clone is `got remote set-url origin got::follow:<locator>`.

Every pin follows, including a pointer file: it names its repository inside its own document, so a
clone from `--pointer` records `got::follow:/path/to/pointer.json`. The path keeps answering when
discovery is off, which is why it is recorded rather than the name it contains.

A `.torrent` file is the same publication in BitTorrent's own document format. Its info dict is
copied byte for byte from the snapshot torrent, so the info-hash it carries is the one the magnet
and packed links carry; got adds a `nodes` list (BEP 5) holding the publisher's dialable
addresses, which is what makes the file work on its own. It is about 189 bytes — heavier than a
packed link, but a file can be attached, copied to a USB stick or fetched by a script where a chat
message cannot. Because the document carries the info dict, a consumer holding it needs no BEP-9
metadata exchange: the first request can already be for the snapshot's pieces. Cloning from a file
records the **magnet link** it names as the origin, not the path, because a path stops working on
the next machine.

Magnet v1 is strict on purpose: `xt` must be exactly one `urn:btih` hash (40 hex or 32 base32),
and every parameter nothing here can honour — the webseed and discovery hints (`ws`, `as`, `xs`),
and anything else unknown — is **rejected with a reason** instead of being ignored, because a
silently dropped parameter would promise reachability the client cannot deliver. `tr` is the one
exception since trackers shipped: it names announce targets the swarm honours (see
[`seeding.md`](seeding.md#trackers) and
[`plan/tracker.md`](plan/tracker.md)):

```console
$ got resolve --magnet 'magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&ws=http://webseed.example/file'
got: invalid magnet link: parameter "ws" is not supported in magnet v1
```

The hash rule refuses v2 links the same way:

```console
$ got resolve --magnet 'magnet:?xt=urn:btmh:1220deadbeef&x.pe=127.0.0.1:6881'
got: invalid magnet link: xt "urn:btmh:1220deadbeef" is not a urn:btih: info-hash (v2/urn:btmh links are not supported)
```

`x.pe` peer hints are optional. A link that carries them dials exactly those
addresses and needs nothing else — the hints are the whole network definition
its publisher chose, so such a link never touches the DHT. A link that names its
swarm by info-hash alone (`magnet:?xt=urn:btih:<hash>` with no `x.pe`) is
usable wherever discovery is on: the same DHT announces that make a
name-only `got1…` clone work also answer per info-hash, so the snapshot and
every chunk are found without a single explicit address, and the client
announces what it just verified like any other swarm member. With `GOT_DHT=off`
(or `--offline`) the peer-less link is refused up front, naming the remedy:

```console
$ got resolve --magnet 'magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567'
got: dht discovery is disabled: the locator names no peers and discovery is off: set GOT_DHT=on (and GOT_DHT_BOOTSTRAP for a private swarm), pass --peer, or ask the publisher for the link `got serve` prints, which carries its address
```

Peer discovery has one owner: `internal/dhtx` resolves repository names and hands peer lists to
the torrent client, whose own DHT is switched off (`NoDHT`) so the two cannot disagree or
duplicate the work. PEX stays on, and both paths drop addresses that name this node, so a seeder
never dials itself through a router that will not hairpin.

`GOT_DHT=off` (or `--offline`) disables name discovery; `--bootstrap NODE` points a client at a
private DHT instead of the public routers.

## What an update costs, and the knob that decides it

History is split into chunks before anything is signed, and a chunk's identity is its bytes: an
update re-sends only the chunks whose object lists changed. Boundaries are content-defined — a
commit's own id decides whether it may end a chunk — so appending to a fork leaves the earlier
chunks identical to its upstream's.

That makes the chunk size the number that decides what an update costs. It is `--chunk-bytes`
(`GOT_CHUNK_BYTES`), default **512k**, measured on a five-commit fixture of 300 KB files:

| target | chunks | an update rebuilds |
| --- | --- | --- |
| 4 MB (the old behaviour) | 1 | 1 of 1 — the whole repository |
| 512 KB (default) | 3 | 1 of 3 — about a third |
| 64 KB (`--chunk-bytes 64k`) | 5 | 1 of 5 |

The trade is torrent count against update size: a smaller target means more torrents (and one DHT
announcement each) but a publication that costs roughly one chunk instead of the repository. This
repository (7 MB of history) plans 13 chunks at the default.

## Verification order

Fixed and load-bearing — every consumer runs it before a single object reaches Git:

1. Repository ID, snapshot format 1 and the ML-DSA-87 public key's SHA-384 commitment.
2. ML-DSA-87 signature over the canonical snapshot v1 bytes with that committed public key.
   Ed25519 repository signatures and all other formats are rejected.
3. Sequence monotonicity — a lower sequence, or an equal sequence with a different digest, is
   fatal.
4. Per-chunk info-hash plus the signed sha256 and size.
5. `git index-pack` for every chunk and `git fsck --strict` (or the built-in engine's equivalent,
   which enforces the same rules — the parity suite runs every crafted hostile object past both
   engines and requires the same verdict).
6. Applied refs equal the signed refs map, exactly.

On the magnet path the snapshot torrent's bytes are bound to the link's info-hash by the torrent
piece hashes before the same order runs, which is why a hostile link fails at the signature stage
and a renamed snapshot torrent fails the name/content cross-check.

Discovery never becomes a verification step: anything that finds content may only decide what to
*request*. Availability failures are reported as availability failures, never as integrity
failures, or the reverse.

## The consumer cache

`$GOT_CACHE`, else `$XDG_CACHE_HOME/got`, else `~/.cache/got`, one directory per repository ID:

```
~/.cache/got/cache.lock                    cache-root lock: shared by fetch and the serving
                                           commands, exclusive for prune
~/.cache/got/repos/<got1-repository-id>
  mirror.git/                 verified bare mirror; upload-pack serves this
  snapshots/<sequence>.json   verified snapshot history
  state.json                  highest verified sequence + digest (rollback guard)
  lock                        one fetch at a time per repository
~/.cache/got/chunks/chunk-<sha256>.pack   content-addressed chunk store, shared by every
                                          repository in this cache root: cloning a fork after
                                          its upstream downloads only the new chunks
~/.cache/got/dht/<repository>/            DHT peer state for name resolution
~/.cache/got/magnets/<snapshot-infohash>/ snapshot torrent data dir (magnet path only)
```

`state.json` is the rollback guard: a snapshot whose sequence is lower than the recorded one, or
equal with a different digest, is refused before any artifact is touched.

That layout only grows, by design: a verified snapshot stays so the clone keeps working offline and
so the guard keeps its evidence. A subscriber to an active repository therefore ends up holding every
publication it ever saw, one cumulative chunk pack each. Two commands bound it:

The numbers below come from a real two-publication cache:

```console
$ got cache info --cache /tmp/got-pq-quickstart.CP0X4y/consumer-cache-2
cache /tmp/got-pq-quickstart.CP0X4y/consumer-cache-2
chunks 2 packs 783 bytes
repositories 1 total 51191 bytes
repository got1y2tpwo34au3kzgtmarlqdrsinihj4ups3lebaui3ecw5yw2ragrfry33ylwxv3gp3drm4t3b2lrbjppimuo3jjncaa6ehcrgy5j3bimkzxgafqc6hc2g6s7cmvyhgtq7
  sequence 2
  snapshots 2 1,2
  bytes 50408
```

`prune` keeps the newest `--keep` snapshots, every snapshot at or above the sequence the state
record names, and every pack a retained snapshot references — and deletes the rest, with each
deleted pack's torrent document. It never touches `state.json`, the mirror of the newest verified
snapshot, or the torrent database, so the guard still refuses an older sequence and offline work
still answers afterwards. A prune also waits for you: it takes the cache's exclusive lock, so it
will not start while a clone, fetch, `got seed` or `got serve` is using the cache, and the
serving commands hold that same lock so prune cannot delete a pack they have open. One resident
is invisible to that lock today: the daemon. `got daemon` seeds cache roots without holding the
cache lock — and a plain `got clone` with default daemon policy registers its own cache root as
a side effect — so a prune can delete packs the daemon is serving: the daemon's statistics keep
counting the deleted torrent and a consumer that asks for it starves ([#38](https://github.com/pijalu/got/issues/38)).
Until that is fixed, coordinate by hand: `got daemon stop`, prune, then `got daemon start` —
the restart rescans the roots, so what the daemon serves matches what the prune left behind.

## Git is optional

`got` is an all-in-one Git client, not a wrapper: `init`, `add`, `commit`, `log`, `diff`, `show`,
`branch`, `checkout`, `merge`, `rebase`, `tag`, `remote`, `pull`, `publish`, `resolve`, `clone` and
`daemon` all work with no
`git` binary on `PATH`. If git is installed it is used, because it is the reference implementation
and the authoritative path; on a machine without git the built-in
[go-git](https://github.com/go-git/go-git) engine answers the same questions — pack assembly, pack
indexing, ref reconciliation and a re-hash-based integrity check, in the same verification order,
with the same refusals.

Two operations still need canonical git. Serving `git clone got://<repo>` to a third party needs
it because that client *is* git — the helper serves the verified mirror through `git upload-pack`.
And a push (`got push`, or `git push` against a `got::` remote) needs it **on both ends**: the
client drives `git push`, and the daemon receiving the pack runs `git receive-pack` plumbing
([`git.md`](git.md) §Push). `got clone` and `got pull` have no such requirement.

A repository `got` writes is an ordinary repository: canonical `git` opens it without repair and
`git fsck --strict` stays clean, which is a gate in the test suite rather than a claim.

## Being a good peer

Every verified chunk stays servable, so a consumer is a peer, not a leecher:

```sh
got seed --cache ~/.cache/got        # serve and announce everything this cache holds
got daemon start                     # the same job, kept alive past this terminal
got clone --peer 127.0.0.1:6881 --magnet 'magnet:?xt=…' dir   # dial an explicit peer for bytes
```

`--peer ADDR[,ADDR]` adds dial hints to any clone, fetch or resolve; it supplements discovery
rather than replacing the snapshot locator, because the bytes and the signed record are found
separately. A bare repository name still needs its DHT item; a pointer or a magnet already
carries everything except the addresses.

`got publish` and `got serve` announce what they seed immediately, refresh every 30 minutes, and
deregister on exit. The daemon announces what it holds for as long as it runs — `got publish`
hands its swarm over on ctrl-c, so the seed survives the terminal (`seeding.md` §7b). A partial
holder is useful: peers merge their sources per chunk, so the chunks you happen to have count.
[`seeding.md`](seeding.md) covers what a cache node serves and what it costs.

## Security model

Trust rests on the repository key, not on the transport:

- a pointer or a magnet link is unauthenticated input, so a hostile one cannot inject content;
- rollback and equal-sequence conflicts are fatal;
- the swarm is read-only and writes are keyed: a push (`got push`) authenticates with the
  repository's own signing key, so there is no anonymous write path to attack — a stranger
  gets a refusal, not a write;
- published snapshots cannot be revoked, only superseded — if a secret reaches a published
  commit, rotate the secret;
- torrents add no privacy: publishing reveals peer addresses and there is no access control.

Refused loudly, never partially published: SHA-256 repositories, shallow or partial repositories,
alternates, symlinks inside artifacts, thin packs, LFS payload expectations, oversized metainfo.

## What is proven, and what is not

Proven: the vertical slice end to end against real `git` (`make e2e` drives real clone, fetch and
pull), interop in both directions with canonical git, rollback and equivocation refusal, forged
signature and forged item refusal, path traversal and corrupt pack refusal, cross-machine transfer
over a LAN address (publish on one cache, clone and pull on another with `git` absent from `PATH`),
a clone crossing a real NAT through a forwarded port (`make e2e-nat`), a publisher behind a NAT
becoming reachable through its own UPnP mapping (`make e2e-nat`), a mainstream third-party
BitTorrent client fetching a publication byte for byte (`make e2e-interop`), two dozen concurrent
consumers served by three seeders within their peer cap (`make e2e`), and the per-target build/test
matrix in [`platforms.md`](platforms.md).

Not proven: real-internet scale (thousands of peers across networks), carrier-grade or symmetric
NAT traversal, and clients that would have to reach the seeder by magnet or DHT alone. `got` listens
on every interface by default and advertises a routable address (the host it was told to bind, else
the host's outbound address, else the router's external address over UPnP), so a publication is
consumable from another machine on the same network, or through a router that maps ports — the
transcripts for each of those claims are in [`platforms.md`](platforms.md).
