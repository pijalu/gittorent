# Tracker announce and default-list plan

Status: shipped. This document extends [`../plan.md`](../plan.md) and
[`plan/daemon.md`](daemon.md). It does not change the verification order, the
read-only nature of the swarm, or any acceptance gate already shipped. The key
words **MUST**, **MUST NOT**, **SHOULD**, and **MAY** have their usual RFC 2119
meanings. Gate results are recorded under [§7](#7-acceptance-gates).

## 1. The decision

`got` does not require a tracker: peers can come from the DHT, from hints in a
locator, and from PEX. Tracker announces are nevertheless enabled by default.
A publication uses the daily-refreshed `ngosang/trackerslist` `trackers_best`
set, with cached and embedded fallbacks, unless the operator selects explicit
trackers or disables them. A publication that names a tracker SHOULD work with
any conventional client that reads the same metainfo.

Announces are availability hints, never verification inputs: a tracker tells a
client *where bytes might be* (BEP 3 `get_peers` for a centralized world), the
same role the DHT and `x.pe` hints already play. Nothing a tracker says can
change what a client accepts — [`../plan.md`](../plan.md) §3.1 keeps the
verification order fixed, and discovery never becomes a verification step.

Non-goals:

- No tracker server is shipped with got. `internal/testtracker` stays a test fixture.
- No scrape-driven behaviour beyond what the announce client library already
  does; scrapes are optional (BEP 48) and never gate anything.
- No private-torrent flag (`private` key) in v1; got publications are public by
  construction (no access control — stated in every security section).
- Tracker support does not change either packed-link generation: current
  `gotp2:…` and legacy `gotp1:…` links stay repository identity + sequence +
  snapshot info-hash + peers. A publisher who wants a tracker in a link hands
  out a magnet (which may carry `tr=`) or a torrent file instead.

## 2. Where the tracker URLs travel

Three carriers, mirroring how peers already travel:

1. **Metainfo** — `announce` + `announce-list` (BEP 12) written into every
   torrent a publication stages. The info dict is untouched, so info-hashes,
   chunk names, snapshot digests and signatures do not change; two publications
   of the same bytes with different tracker lists produce different metainfo
   documents but the same swarm. This is the primary carrier: any client that
   opens the publication's torrents announces to the same trackers.
2. **Pointer file** — optional `trackers` array next to `peers`. The pointer is
   unauthenticated input (as before): a hostile pointer can only point a client
   at bytes that fail verification, and at a tracker that wastes its time.
3. **Magnet links** — `tr=` is honoured. The v1 strictness stays for
   everything else (`xt` exactly one `urn:btih`; `dn`, `xl`, `x.pe`); the
   old refusal text ("nothing here would honour them") was the honest reason
   to reject `tr=`; honouring trackers removes that reason. `ws`/`as`/`xs`
   stay refused (no webseed support in this build).

The packed link stays peer-only (non-goal above). A `--torrent` file and the
staged `.torrent` documents carry the announce-list verbatim.

## 3. Who announces, and when

- **Publisher** (`got publish`, `got serve`, and the daemon mounting a
  publisher source) announces `started` when seeding begins, re-announces on
  the tracker's `interval`, and sends `stopped` on clean shutdown. A
  publication whose metainfo names no tracker announces to nothing new — the
  DHT/PEX behaviour is unchanged.
- **Consumer** (clone/fetch, `got seed --cache`, daemon cache roots) announces
  what it verified to the trackers the metainfo names — the ordinary
  BitTorrent contract ("everyone who holds bytes announces them"). A consumer
  that fetched through a pointer with `trackers` announces to those URLs for
  torrents it mounts from that fetch.
- **Explicit configuration** (`--tracker`, `--tracker-list`, `GOT_TRACKERS`,
  `GOT_TRACKER_LIST`) replaces the public default and adds its URLs to every
  torrent the process mounts, on top of metainfo and locator carriers.
- `--no-tracker` / `GOT_NO_TRACKER=1` outranks every configured and carried
  tracker without disabling DHT. Publishing with it strips old metainfo
  carriers as well as omitting new pointer and magnet carriers.
- `--no-announce` keeps its meaning: seed silently. It suppresses tracker and
  DHT announces but does not remove publication carriers.
- `GOT_DHT=off` / `--offline` forbid discovery. A tracker announce is neither
  DHT nor a dial: `--offline` with an explicit `--tracker` MUST be legal —
  the tracker is a named endpoint, not discovery. A publication whose only
  reachability is a tracker therefore works fully offline-DHT.

Default resolution order is: daemon/context override → `GOT_NO_TRACKER` →
`GOT_TRACKERS` → `GOT_TRACKER_LIST` → refreshed/cached/embedded default.
Explicit CLI flags select their corresponding environment entry before helper
or daemon handoff. Metainfo and pointer URLs then apply to their own torrents
and configured URLs apply process-wide, unless `--no-tracker` suppresses all of
them.

## 4. Client wiring

The torrent client library (anacrolix, vendored API surface already in the
tree) implements BEP 3 announce, BEP 12 tiers, BEP 15 UDP announces, event
sequencing (`started`/`completed`/`stopped`), interval/min_interval honouring,
and per-tracker backoff. got does not reimplement an announcer; it:

- stops forcing `DisableTrackers` in the client configs when tracker URLs are
  in play (metainfo-carried or configured), keeping the current hard-off
  default for torrents that name none;
- sets `announce`/`announce-list` on the metainfo documents it builds
  (`internal/artifact.buildMetainfo`) — top-level keys only, so the info dict
  and therefore every info-hash is unchanged;
- injects configured trackers into the specs it mounts
  (`internal/torrentx` peer/transfer engine), and into the synthesized
  snapshot metainfo a magnet or pointer flow builds;
- validates URLs it is explicitly given (`--tracker`/`GOT_TRACKERS`/`tr=`)
  with the same tracker-URL rules transmission applies (`http(s)://`,
  `udp://`; reject `ws://` and non-tracker schemes with a remedy).

Tier semantics (BEP 12): `--tracker A,B` is one tier; a second `--tracker`
flag is the next tier. Within a tier the client tries all URLs before moving
on; tiers are tried in order. This matches intermodal's `--announce-tier`
semantics and keeps `--tracker URL` alone equivalent to the plain `announce`
field.

## 5. CLI and configuration surface

- `got publish --tracker URL[,URL]…` (repeatable) / `GOT_TRACKERS` — writes
  `announce` (first URL) and `announce-list` into every staged torrent, the
  `trackers` array into the pointer, and prints a `tracker <url>` line per
  URL in the publish output (parseable like the other `key value` lines).
- `got serve --tracker…` / `got seed --tracker…` / `got seed --cache
  --tracker…` — inject into every mounted torrent. `GOT_TRACKERS` supplies
  the same for scripts.
- `got daemon start --tracker…` — persists the tracker list in the daemon's
  JSON state (`daemon.json` — plain editable file, consistent with the
  no-database rule) and applies it to every root it mounts, publisher sources
  and cache roots alike. `got daemon status` shows the active tracker list.
  Remote daemons are administered the same way (the operator sets it at
  start; it is server-side configuration, not a per-client credential).
- `got resolve`/`got clone`/`got pull` accept the same three flags and honour
  metainfo, pointer, and magnet carriers. `git fetch` receives the selection
  through `GOT_NO_TRACKER`, `GOT_TRACKERS`, or `GOT_TRACKER_LIST`.
- With no explicit selection, got reads `$GOT_CACHE/trackers/best.txt` and
  `best.json`. Entries older than 24 hours refresh, in order, from
  `raw.githubusercontent.com/ngosang/trackerslist/master/trackers_best.txt`,
  `ngosang.github.io/trackerslist/trackers_best.txt`, and
  `cdn.jsdelivr.net/gh/ngosang/trackerslist@master/trackers_best.txt`.
  Refresh has an 8-second overall bound. Failure falls back to stale cache,
  then the embedded 20-entry snapshot, with a warning; explicit list errors
  are fatal instead. Lists are bounded at 32 URLs and 256 KiB.
- `--no-tracker` and `--tracker-list FILE_OR_URL` are available everywhere
  `--tracker` is. The three choices conflict and produce a usage error.
- Magnet policy: `tr=` accepted, parsed into the locator's tracker set,
  announced through the same path. The magnet-v1 refusal error text is
  updated to refuse only what is still unsupported.

## 6. Failure modes and honesty rules

- A tracker that is down costs nothing: announce failure is logged (debug
  level, consistent with log hygiene #13) and the swarm works as before. It
  MUST NOT fail a publish, clone or fetch — availability hints fail as
  availability.
- A tracker that lies (returns garbage peers) is filtered by the existing
  peer machinery; a tracker that says "you are the only peer" cannot make a
  client accept anything.
- Announces reveal the publisher's/consumer's IP to the tracker operator —
  the same disclosure the DHT and PEX already make to peers. Docs state it.
- Statistics: `got daemon statistics` prints a `tracker_announcing` gauge in
  the same style as the existing announce count (`TrackerAnnouncing` in the
  `--json` document): how many mounted torrents carry announce URLs and are
  being announced. It is a liveness gauge, not a contact count — 0 under
  `--no-announce` or `--no-tracker` — and the
  announce schedule belongs to the client library. That a tracker was
  actually contacted is proven by the gate tests, which read the tracker
  side ([§7](#7-acceptance-gates)).

## 7. Acceptance gates

1. Metainfo round-trip: publish with `--tracker` → every staged torrent
   decodes with the announce-list; info dict byte-identical to a trackerless
   publish of the same bytes (info-hash equality asserted).
2. Publisher announces: `make e2e`-style loopback with
   `internal/testtracker` — publish with `--tracker http://127.0.0.1:PORT/announce`,
   the tracker records a `started` announce for the snapshot and chunk
   info-hashes from the seeding process.
3. Tracker-only discovery: fresh consumer, `GOT_DHT=off`, no `--peer`, no
   pointer hints — clone succeeds by asking the tracker alone.
4. Stop event: publisher exits; tracker records `stopped`.
5. Magnet `tr=`: locator with `tr=` announces; the other strictness refusals
   keep their exact texts.
6. Daemon: `got daemon start --tracker` → tracker announces for cache-root
   torrents; `daemon.json` carries the list; `status` prints it.
7. `--no-announce` suppresses tracker announces; `--offline` + `--tracker`
   still publishes and announces.
8. A fresh local cache supplies the CLI default; `--tracker-list` replaces it;
   `--no-tracker` strips pointer/magnet/metainfo carriers and announces none.
9. A peerless magnet with only tracker discovery resolves with DHT off,
   including exact-metainfo announce lists.

**Results** — all nine gates are green on the tree that shipped this
document; each proof reads the tracker side, never just the client's word:

| Gate | Proof |
|---|---|
| 1 | `internal/artifact` `TestIngestWithTrackersNamesAnnounce` and `TestReAnnounceKeepsTheTorrent`: the announce-list round-trips through stage and re-stage, the info dict (and therefore every info-hash) is unchanged |
| 2, 4 | `internal/e2e` `TestE2ETrackerDiscovery`: the seeding publisher `started` for the snapshot and every chunk, and `stopped` on exit; the event pair is pinned at unit level by `internal/torrentx` `TestPeerAnnouncesStartedAndStopped` |
| 3 | the same e2e test clones through a pointer with the peers stripped (`--offline`, tracker tier the only discovery), and `internal/torrentx` `TestFetchThroughTrackerAlone` proves the fetch alone |
| 5 | `TestE2ETrackerMagnet`: a magnet whose carriers include `tr=` announces and transfers with the DHT off; the still-refused parameters keep their exact texts (`TestE2EMagnetRejectsHostileLinks`, `internal/pointer` `TestPointerTrackerTiers`, `internal/artifact` `TestParseRejectsHostileDocuments`) |
| 6 | `TestE2EDaemonTracker`: `got daemon start --tracker` announces from the daemon process, persists the list in `daemon.json`, and `status` prints it |
| 7 | `TestE2ETrackerNoAnnounce` plus `internal/torrentx` `TestNoAnnounceSilencesTheGauge`: the carriers survive, the announces do not happen |
| 8 | `TestE2EDefaultTrackerCacheAndNoTrackerSwitch` and `TestE2ETrackerListFileOverridesDefaultCache`: real CLI publishes use the fresh cache or explicit file, then strip reused carriers and make no new announces under `--no-tracker` |
| 9 | `TestE2EFetchExactMetainfoTrackersWithDHTOff`: a real CLI clone with no peer hints resolves metadata and content through the tracker; `internal/torrentx` `TestFetchThroughMetainfoTrackerAlone` isolates the exact-metainfo gate |

### What shipped, precisely

- Carriers: `announce` + `announce-list` (BEP 12 tiers) in every staged
  torrent and `--torrent` file, a `trackers` tier array in the pointer, and
  `tr=` on the magnet `got publish` prints.
- Announcing: refreshed/cached/embedded `trackers_best` by default;
  `--tracker` / `--tracker-list` on `resolve`, `clone`, `pull`, `publish`,
  `serve`, `seed`, and `daemon start` replace it. A daemon job inherits its
  process's actual startup set. Changing a running daemon's set or disabled
  state refuses with the stop-and-restart remedy instead of silently
  disagreeing. `--no-tracker` suppresses every carrier; `--no-announce`
  suppresses announces while preserving publication carriers.
- `got daemon status` prints the active tracker list; `got daemon statistics`
  prints the `tracker_announcing` gauge (§6).
- Magnet nuance: `tr=` is itself a discovery source, so a link with no `x.pe`
  resolves with DHT off through the tracker alone. Exact `.torrent` announce
  lists receive the same treatment. If trackers and DHT are both disabled, a
  peerless locator retains the explicit discovery-off refusal. Pointer
  carriers likewise clone through their tracker tier with `--offline` (gate 3).

## 8. Milestones

- **T1** Metainfo + pointer carriers and publish surface (`--tracker`,
  `GOT_TRACKERS`, output line), artifact info-hash equality gate.
- **T2** Client wiring: tracker enablement, spec injection, magnet `tr=`,
  serve/seed/daemon flags + `daemon.json` persistence, statistics counter.
- **T3** Acceptance gates 2–7 as tests; docs update (the "trackers and
  webseeds are out" statements, magnet strictness paragraph, seed guide).
- **T4** Embedded/default list refresh, file and URL lists, consumer flags,
  `--no-tracker`, BEP-12 tier preservation, exact-metainfo discovery, and
  daemon configuration parity.

## 9. Research references

- transmission `libtransmission/announce-list.cc` — tier normalization
  (scheme-sibling coalescing), announce→scrape derivation, URL validation.
- transmission `libtransmission/announcer.cc` / `announcer-http.cc` /
  `announcer-udp.cc` — event sequencing, interval/min_interval, backoff,
  BEP 15 handshake. Reimplemented by the client library, not by got.
- intermodal `src/subcommand/torrent/create.rs` — `--announce` /
  `--announce-tier` (comma-separated tier lists, URL parse validation),
  metainfo `announce-list` serialization.
- ngosang/trackerslist `trackers_best.txt` at commit
  `71e1b74deb6fbf3ed20cf8e37c39c3d90e2da24e` — embedded default and the two
  upstream-advertised mirrors; provenance and license are in
  [`../licensing.md`](../licensing.md).
- BEP 3 (tracker protocol), BEP 12 (multitracker tiers), BEP 15 (UDP),
  BEP 48 (scrape) — client-library scope.
