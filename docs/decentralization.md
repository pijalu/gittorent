# Decentralised operation: how `got` works without a server

`got` exists so that copying a Git repository and keeping it correct does not require anyone to
run a server for you. The normative rules are [`plan.md`](plan.md) §9; this page explains the
model, what it promises, what it refuses to promise, and what is already shipped.

## 1. What "decentralised" means here

Three tests. A design passes only if all three hold:

1. **No operator in the path.** Nothing between publisher and consumer has to be run, paid for,
   or permitted by a third party.
2. **No authority.** No component decides *what* a client accepts. Components may decide *whether*
   a client can fetch right now — that is availability — but never *what* it ends up with.
3. **No side channel.** A consumer must not need a file, a hand-delivered address, or a mutable
   record on someone's disk before the first byte can arrive.

`got` passes 1 and 2 today. Test 3 is the product direction this document specifies: today the
share path is a pointer file or a magnet link carrying peer addresses, and a link is a side
channel, so the decentralisation is currently *verification-complete but discovery-incomplete*.

## 2. Your freedom is three things you own

| You keep | Why it matters |
|---|---|
| **The repository key pair** | Its got2 commitment is the repository's identity. Nobody can issue, suspend or revoke it. |
| **A signed snapshot history** | Every state you ever verified stays locally verifiable forever. No server has to confirm it. |
| **A plain bare Git mirror** | Your last verified copy is an ordinary bare repository: `git` alone can read it, even if `got` disappears. |

If all three of those live on your machine, no outage, policy change, or shutdown elsewhere can
take your history away from you. That is the concrete meaning of "user freedom" in this project.

## 3. Identity: the repository *is* its key commitment

- A current repository ID starts with `got2` and encodes an Ed25519 BEP-44 discovery public key
  plus SHA-384 of an ML-DSA-87 authentication public key. Each v2 snapshot carries that ML-DSA-87
  key; verifying its signature and checking the ID commitment authenticates the publication.
- The two keys have deliberately different powers. Ed25519 signs only the discovery record that
  points to the newest snapshot; ML-DSA-87 alone authenticates repository content. There is no
  certificate, domain name or registry authority, and discovery never becomes a trust anchor.
- **Consequence, stated plainly:** losing the key pair ends the identity — nothing can reissue it —
  and stealing the ML-DSA-87 private key allows content forgery. There is no help desk in a system
  with no authority.
- The PKCS#8 key pair sits at `<git-dir>/got/keys/repository.mldsa87.pem` with mode `0600` and is
  never included in any artifact. Explicit got1 migration retains the old discovery key file.
- Existing got1 identities require `got init --post-quantum`; ordinary init never rotates one.
  Legacy Ed25519-only fetches require `GOT_ALLOW_LEGACY_ED25519=1` as a temporary migration opt-in.

## 4. Discovery: three questions, no server

| Question | Answer | Status |
|---|---|---|
| How do I find the newest snapshot for an ID? | a BEP-44 record in the DHT, keyed and signed by the Ed25519 discovery key | shipped |
| Who has the bytes? | DHT peer lookup per info-hash, PEX, plus `x.pe`/`--peer` hints | shipped |
| How do I reach any node at all? | any reachable DHT node as a bootstrap point (`--bootstrap`, `GOT_DHT_BOOTSTRAP`) | shipped |

`got clone got2…` and `got resolve --id got2…` use all three: look up the record, verify it against
the Ed25519 discovery key the ID encodes, ask `get_peers` for the snapshot's info-hash, fetch the snapshot
as its own torrent, then authenticate its ML-DSA-87 signature exactly like a pointer. The record never becomes a verification
step; it only names bytes.

The pieces, in plain language:

- **The signed record** is an ordinary BEP-44 mutable DHT item, signed with the Ed25519 discovery key and
  stored at `sha1(discovery-pubkey ‖ "got/v1")`. Its value is small: `v1|<info-hash of the snapshot torrent>`.
  It says *where bytes are*, never *what they are*, so the record cannot smuggle content.
- **The snapshot is a torrent too.** Its info-hash names the exact bytes, so the record points at
  immutable content. That is why an out-of-date record cannot corrupt anything: it can only fail.
- **Records are refreshed, not trusted forever.** DHT items expire after roughly two hours, so a
  publisher re-announces about every 45 minutes (with jitter) and re-announces each info-hash it
  serves about every 30 minutes. Republication is idempotent: same sequence, same bytes.
- **Peer lookup is ordinary BitTorrent.** `get_peers` for the snapshot info-hash, then for each
  chunk info-hash; `announce_peer` while seeding; PEX to learn about peers already in the swarm.
- **Hints always work on their own.** If you have an address, `got` dials it: `--peer ADDR` (or
  `GOT_PEERS`) with a pointer or magnet needs no DHT at all, and `TestE2EExplicitPeerAlwaysWorks`
  clones with discovery switched off. Discovery is a convenience, never a prerequisite — two
  nodes can always talk without a third party.
- **You may refuse to announce.** Serving without announcing is legal; you are simply not
  findable.
- **Everyone who holds bytes announces them.** `got publish` and `got serve` announce the chunks
  and the snapshot they seed; `got seed` announces everything a client cache holds; `got daemon`
  announces whatever its registry covers — publisher sources and consumer caches alike — and
  keeps the announcements alive across sessions. Announces are refreshed every 30 minutes and
  dropped on shutdown, which is what "leaving the swarm" means in a protocol with no unannounce
  message.
- **A tracker is never a requirement, and public trackers are a replaceable default.** Got
  refreshes `ngosang/trackerslist` with cached and embedded fallbacks. `--tracker` and
  `--tracker-list` select a specific set; `--no-tracker` opts out without disabling DHT;
  `--no-announce` silences tracker and DHT announces while preserving publication carriers
  ([`plan/tracker.md`](plan/tracker.md)).
- **"No peer yet" is a wait, not a failure.** A transfer with a discovery source keeps asking while
  it runs, and the peer set for each chunk is merged from every source: the locator's hints, the
  DHT, and what earlier transfers learned. Two seeders holding different halves of a publication
  are therefore one usable source, not two useless ones.

## 5. Transport: peers are symmetric

- Standard v1 torrents over TCP (uTP on the target list), single-file per chunk. Nothing
  `got`-specific goes on the wire, so any BitTorrent client can carry the payload.
- `got serve` seeds and dials with equal standing. There is no "server mode" and no consumer tier
  that depends on someone else's infrastructure: once you verify chunks, you can serve them.
- **NAT is a cost, not a wall.** Outbound alone is enough to consume. To be *dialled* you need a
  mapped port (UPnP/NAT-PMP where available). Behind a symmetric NAT you can fetch and cannot be
  reached — a limitation of the network, not of the design. Relays are deliberately excluded,
  because a relay is just a server with extra steps.

### Being a good peer

A node that only downloads costs the swarm bandwidth and returns none. Three habits make the
difference:

- **Leave it running.** `got serve` (publisher) or `got seed` (after a clone) is the whole
  contribution; both are boring foreground processes. `got seed` needs nothing but your cache.
  `got daemon start` is the same contribution kept alive past the terminal — `got publish` hands
  its swarm over on ctrl-c, and the daemon re-announces from its registry every time it starts.
- **Share the disk cost, not the disk.** Chunks are content-addressed and stored once per cache
  root, so seeding a fork and its upstream serves both from one copy — and a partial holder (the
  chunks you have) is genuinely useful, because peers merge per-chunk peer sets.
- **Expect uploads.** Serving spends upstream bandwidth: a full clone of a repository can mean
  uploading about its size. The `upload <infohash> <bytes>` lines a serving command prints are the
  honest measure. There is no privacy in a public swarm either: peers learn each other's
  addresses by participating, so publish only what you would put on a public mirror, and treat
  swarm membership as public metadata.

## 6. Sharing: from link to ID

Shipped today:

```sh
got publish --repo . --pointer /tmp/p.json --listen 127.0.0.1:0   # prints repository, magnet, pointer
got clone --magnet 'magnet:?xt=urn:btih:...&x.pe=127.0.0.1:56023' work
got clone --pointer /tmp/p.json work
```

Name-only discovery is shipped too:

```sh
# on the publisher: copy the got2 repository ID it prints
got publish --repo .
# on the consumer
git clone got::<got2-repository-id> work
```

The difference between the two is the whole point: a magnet or a pointer is a *thing you hand
over*, an ID is *a name you can write in a README or print on a slide*. Both forms end at the same
ML-DSA-87 snapshot verification; the ID only adds discovery.

## 7. Offline

- **Your cache is authoritative for what you verified.** Verified snapshots, chunks and the bare
  mirror never expire locally: no lease, no renewal, no "recheck online".
- **Offline is a mode, not an error.** Resolving something you already verified works with the
  network unplugged. `got` reports `cached true`, which means "this came from your verified
  store", never "this is current".
- **No phone-home.** No telemetry, no update check, no version ping, no counter, no licence
  server. Network I/O happens only when you publish or seed, when you explicitly fetch from a
  hint, or when you enable DHT discovery.
- **Escape hatch forever.** `git clone ~/.cache/got/repos/<repoID>/mirror.git` gives you the last
  verified state as a normal bare repository, readable by canonical `git` alone.
- **Air gap.** `GOT_DHT=off` (or `--offline`) turns discovery off. Everything answerable from hints or the
  cache keeps working; everything else fails inside a bounded timeout with a remedy.

## 8. What you verify, and what discovery cannot do

Since discovery is unauthenticated input, it is worth being exact about the verification order
that never changes (`plan.md` §3.1):

1. ML-DSA-87 signature over canonical snapshot v2 bytes, with the signed public key bound to the
   got2 ID commitment. Legacy Ed25519/v1 requires the explicit migration environment override.
2. Repository ID and format match the request.
3. Sequence monotonicity against *your* cached state — lower is fatal, equal with a different
   digest is fatal.
4. Per chunk: info-hash, plus the signed `sha256` and `size`.
5. `git index-pack` into a staging mirror (a thin pack is refused), then `git fsck --strict`.
6. Applied refs equal the signed refs map exactly.

Nothing discovery produces can be inserted before step 1. A hostile link, record, or peer can
choose *what you request* and waste your time; it cannot choose *what you accept*.

## 9. Threat model

Adversaries are separated by what they can do, not by where they sit. This is the user-facing
summary of the normative table in `plan.md` §9.5.

### 9.1 A malicious peer serving data

| Can | Cannot |
|---|---|
| Serve wrong, truncated, or garbage bytes | Pass `sha256` and info-hash checks |
| Refuse to serve, disconnect mid-transfer, drip bytes slowly | Alter objects: `git index-pack` plus `git fsck --strict` would fail |
| Claim a chunk is something it is not | Change what refs get applied — they must equal the signed map |
| Announce itself as a seeder it is not | Make you accept a snapshot or a sequence you would otherwise reject |
| Learn your IP address while you fetch | Read your repository contents — it already has the public payload; nothing private is published |

Result: the peer costs you time and possibly bandwidth, and can be dropped. It cannot inject
content.

### 9.2 A malicious network or on-path attacker

| Can | Cannot |
|---|---|
| Drop, delay, reorder, or block your traffic | Modify bytes undetected — content addresses and signatures catch it |
| Observe that you are fetching a given info-hash, and correlate IPs | Forge a snapshot without the ML-DSA-87 repository authentication key |
| Replay old bytes | Roll you back below the sequence you already verified |
| Block you entirely | Prevent you from working from your cache |

Result: the network can deny service and observe metadata. It cannot change what you end up
holding.

### 9.3 A malicious DHT node, or a whole eclipse of hostile nodes

| Can | Cannot |
|---|---|
| Refuse to store or return the record | Forge the record — it is signed with the Ed25519 discovery key |
| Return peers that are slow, dead, or hostile | Forge the snapshot the record points to |
| Surround your node with hostile neighbours (eclipse) | Force acceptance of an older sequence |
| Hide an update from you | Learn your private key or your cache contents |

Result: an eclipse attack makes a publication *invisible* to you, and in the worst case leaves you
on the last state you verified: **stale but authentic**. Freshness is monotone local state — an
adversary can hide newer work, never substitute older work.

### 9.4 Compromise of the publisher authentication key

| Can | Cannot |
|---|---|
| Publish arbitrary snapshots for that repository ID | — nothing in the design can stop this |
| Keep control until the operator rotates to a new identity | Take over *other* repositories |

There is no revocation authority, by design. Mitigations are operational: keep the ML-DSA-87 key
pair at `0600` and off backup media you share, compare sequence numbers out of band with the
publisher, and rotate to a successor ID. A stolen authentication key is unrecoverable rather than
recoverable-but-slow. Explicit got1 migration is not revocation: it creates a new got2 identity
that consumers must learn and pin.

### 9.5 What nobody can do

- **No confidentiality:** torrents expose peer addresses, and there is no access control. Publish
  public repositories only.
- **No revocation of copies:** sequence *n* stays verifiable forever. If a secret lands in a
  published commit, rotate the secret; deleting history does not unpublish it.
- **No availability guarantee:** someone has to be online holding the bytes. A serverless network
  cannot promise a seeder exists, and no design that could promise it would be serverless.
- **No privacy from swarm membership:** peers learn each other's addresses by participating, and
  a tracker the publication names sees the address of everyone who announces to it.

## 10. Status: shipped versus specified

| Capability | Today | Where it lands |
|---|---|---|
| Self-certifying repository ID | shipped | — |
| Signed snapshots, rollback protection, chunk digests | shipped | — |
| Magnet link (snapshot-as-torrent) and pointer file | shipped | — |
| Cache-only offline work, `cached true`, plain bare mirror | shipped | — |
| Peers with real (non-loopback) addresses | shipped: every interface is bound, DHT/PEX/uTP/IPv6 are on, UPnP/NAT-PMP maps the port, and any address another machine can dial is accepted | — |
| Resolving a repository ID to its newest snapshot | shipped (signed DHT record) | — |
| Peer discovery for an info-hash | shipped (`get_peers`/`announce_peer` per info-hash, so two seeders with disjoint chunk sets both serve, plus PEX) | — |
| `git clone got::<repoID>` | shipped (name resolution half) | — |
| Announcing what a node holds | shipped (`got publish`, `got serve`, `got seed`, `got daemon`; 30-minute cadence, deregistration on exit) | — |
| Tracker discovery and announces | shipped (daily-refreshed public default with cached/embedded fallback; explicit URL/list flags; metainfo, pointer, and magnet `tr=` carriers; `--no-tracker` and `--no-announce` opt-outs) | [`plan/tracker.md`](plan/tracker.md) |
| Persistent seeding past the terminal (`got daemon`) | shipped (auto-started by `init`/`clone`/`pull`/`publish`/`serve`/`seed`; plain JSON state, no server, no database) | — |
| Serving while downloading (client-seeder hybrid) | shipped (`internal/torrentx.Peer`, one hybrid peer per data directory) | — |
| `GOT_DHT=off` air-gap switch | shipped (also `--offline`) | — |

Name resolution and byte transfer both need no server, so describe `got` as **fully serverless
distribution with a complete verification chain**. What is genuinely not proven is the hostile
network: carrier-grade or symmetric NATs, PEX at real-internet scale, and clients that speak only
magnet/DHT. What is now proven, with transcripts in [`platforms.md`](platforms.md): traversal of a
real NAT through a forwarded port (`make e2e-nat`), automatic port mapping over UPnP (same target),
a mainstream third-party client fetching a publication byte for byte (`make e2e-interop`), and two
dozen concurrent consumers served by three seeders within their peer cap. Say that plainly — the
difference between a spec and a claim is which of those two sentences you use.

## 11. Common questions

**Is a magnet link a server?** No, but it is a side channel: someone has to send it to you. That
is why the target is an ID you can say out loud instead of a link you must copy.

**Does `got` need any always-on machine?** No. Someone must be online holding the bytes you want —
that can be you, and a laptop that was online an hour ago leaves a cache behind.

**What if the publisher disappears permanently?** You keep every sequence you verified, verifiable
forever, plus a bare Git mirror that plain `git` can read. You will not see new work, because
there is nobody to sign it.

**Can a mirror lie to me?** No. A mirror stores signed snapshots and content-addressed chunks.
Lying means failing a check.

**Can someone take my repository away?** Not from you. They can refuse to carry it, or, with your
private key, impersonate it — which is why the key is the whole security model.

## 12. Related documents

- [`plan.md`](plan.md) §9 — normative spec: identity, discovery, transport, trust, failure modes,
  offline behaviour, threat model, acceptance gates.
- [`seeding.md`](seeding.md) — publishing, re-seeding and sharing in practice, today's commands.
- [`feasibility.md`](feasibility.md) — the evidence behind the DHT/mutable-pointer approach.
- [`concepts.md`](concepts.md) — how a publication is built and verified: chunks, snapshots,
  locators, cache layout, verification order, security model.
- [`../README.md`](../README.md) — install, the command map, limits, and where to read next.
