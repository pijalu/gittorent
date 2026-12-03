# `got` — implementation plan

**Source spec:** [`docs/feasibility.md`](feasibility.md) (research date 2026-11-27)
**Plan date:** 2026-11-27
**Target:** vertical-slice MVP (spec §8) then first usable release (§8) — public, read-only Git replication.

**Planned extension:** [`docs/plan/daemon.md`](plan/daemon.md) specifies M20–M25: a default persistent local/remote daemon whose primary purpose is verified seeding, with registry recovery, local auto-start, explicit remote startup, Protobuf/gRPC control, and a direct `--no-daemon` path. M26 separately specifies an authenticated `got push`/receive-pack publisher extension. M20–M26 are shipped on this plan's terms, and the extension does not make the public swarm writable or introduce a repository authority.

---

## 1. Spec review

### 1.1 Accepted as-is

| Spec claim | Plan response |
|---|---|
| Canonical Git owns Git semantics; `got` shells out to `git` | `internal/gitx` wraps `os/exec` with argument arrays, no shell, documented minimum version. Amended by §3.4: go-git owns *local* repository operations (`internal/gitlocal`); canonical git keeps pack/index/fsck/upload-pack, i.e. everything whose bytes are published or verified. |
| Bundles are the primary artifact (bare export has empty-`refs/` edge cases) | MVP publishes single-file Git bundles only. Bare export/dumb-HTTP gateway deferred (§8 "Later"). |
| Stable repository identity = Ed25519 public key; snapshots are immutable and signed | Superseded for new publications by the post-quantum migration: `internal/identity` keeps an Ed25519 key only for BEP-44 discovery and commits an ML-DSA-87 authentication key into each got2 ID; `internal/snapshot` signs v2 records with ML-DSA-87. Legacy got1/v1 decoding remains only for explicit migration compatibility. |
| Torrent info-hashes are immutable; mutable pointer is BEP-44/46 | `internal/pointer` exposes a `Resolver` interface. Shipped: `file` and `dht` (`internal/dhtx`, M7: signed BEP-44 mutable item → snapshot info-hash → `get_peers`). Not shipped: `http`, which would be a server in the discovery path and is no longer planned. Every resolver sits behind the same interface so the deterministic suites stay loopback-only. |
| Never torrent the live `.git` directory | Export stage builds bundles from an explicit ref allowlist into a staging dir; safety test proves secrets/hooks/reflogs/unreachable objects/unreachable refs are absent. |
| Remote helper bridges to local `git upload-pack` on a verified mirror | `cmd/git-remote-got` implements `capabilities`/`option`/`connect git-upload-pack`; `git push` fails with an explicit read-only error. |
| Rollback / equal-sequence conflicts are High severity | State file stores highest verified sequence + snapshot digest; equal sequence with different digest and lower sequence are fatal. |

### 1.2 Gaps found — decisions taken

1. **Snapshot schema is illustrative, not normative.** Spec §5.2 says "must also define canonical encoding, signature bytes, previous snapshot references, extension versioning" without specifying them.
   → Plan fixes them (see §3.2). Signature covers a domain-separated canonical byte string; `signature` is excluded from its own input.
2. **Repository ID encoding unspecified** (`<base32-repository-public-key>` is prose only).
   → Current identity: `got2` + lowercase base32 (RFC 4648, no padding) of `discovery-public-key || SHA-384(ML-DSA-87-public-key)`, where the discovery key is the raw 32-byte Ed25519 BEP-44 key. The 80-byte payload produces a 132-character ID. The ML-DSA-87 public key is carried in every v2 snapshot and its digest must match the ID commitment. Legacy `got1` + base32(raw 32-byte Ed25519 key) remains a 56-character, explicitly gated compatibility identity; it is not generated for new repositories.
3. **No acceptance test defines "delta correctness" for the MVP** while §8 allows full bundles only.
   → Decided: deltas do not earn their complexity, and the declared-but-unimplemented surface is removed from snapshot v1 — the `role: "delta"` value and the artifact `prerequisites` list it required. Chunks already are the delta mechanism: chunks are content-addressed, so an update transfers only the chunks whose object lists changed, and a fork seeds every chunk it shares with its upstream. A delta artifact could never satisfy the invariants that make that work: it is not a self-contained, independently indexable pack, and its prerequisite chain belongs to the upstream's engine-specific base bytes, so it gives a fork nothing to seed (§3.2 rejected alternatives). A snapshot naming a delta role — or carrying the removed `prerequisites` key — is refused loudly as `unsupported snapshot` / unknown field. Any future delta format requires a new snapshot generation beyond v2 with its own verification order, never as an undeclared role in v1 or v2.
4. **`anacrolix/torrent` `v1.63.0` transitive pin.** `research/poc` needed `GOWORK=off` and a `replace` to research sources. Production must use the released tag with the pseudo-versioned `anacrolix/dht/v2` it declares — verified: `go get github.com/anacrolix/torrent@v1.63.0` resolves and builds on go1.27.4.
5. **PoC helper detour.** `research/poc` re-serves a bare export over `upload-pack` and reads descriptors from an unsigned local JSON file. Production differs: verified persistent bare **mirror** in cache, signed snapshot, strict verification order. PoC stays as research provenance only.
6. **Symlink handling.** `metainfo.Info.BuildFromFilePath` follows symlinks. Plan hashes a single regular file after `os.Lstat`, and the export stage rejects any non-regular file in the bundle list.
7. **Helper stdin discipline.** After `connect git-upload-pack` the helper must hand the *unread remainder* of stdin to the child (buffered bytes first, then the raw fd). Implemented explicitly and covered by an e2e clone test that installs the real helper on `PATH`.
8. **Publisher key location.** Private keys must not be exported. The got2 Ed25519 discovery + ML-DSA-87 authentication key pair is stored as PEM/PKCS#8 at `<git-dir>/got/keys/repository.mldsa87.pem` with `0600`, alongside publisher state — inside the live `.git` but never part of an artifact. Explicit got1 migration retains `<git-dir>/got/keys/repository.ed25519` for recovery; new snapshots expose only the ML-DSA-87 public key.

8. **A pointer file is a side channel, and the spec has no share path that does not need one.** §8 assumes a mutable pointer (file, then BEP-44/46) that someone transmits before the first fetch.
   → §3.2c adds magnet v1: the snapshot is published as its own single-file torrent, so its info-hash *is* the locator. The pointer stays supported unchanged; the magnet path removes the out-of-band step without changing the trust anchor (signature + signed digests).

### 1.3 Residual risks carried into implementation

- Public DHT / NAT / third-party-client interoperability was unproven when this section was
  written (spec §1 confidence boundary): MVP tests are loopback-deterministic and the DHT tests (M7)
  run over loopback UDP nodes, never dialling the public routers. Since then NAT traversal, UPnP
  port mapping, third-party client interop and two-dozen-consumer concurrency were measured and are
  asserted by `make e2e-nat`, `make e2e-interop` and `make e2e`; the remaining risk is real-internet
  scale and carrier-grade NAT. See [`platforms.md`](platforms.md).
- Public torrents leak peer IPs and provide no access control (spec §7 High). Documented in README; no mitigation in MVP.
- `got` name collides with Game of Trees (spec §7 Medium). `git-remote-got` is the unique helper name; install path never overwrites an existing `got`.

---

## 2. Architecture

```
cmd/got/                 CLI: install, serve/publish, clone, resolve (ls-remote)
cmd/git-remote-got/      Git remote helper (capabilities/option/connect)
internal/gitx/           git exec wrappers: rev-parse, refs, pack-objects, index-pack,
                         fsck, upload-pack
internal/gitlocal/       go-git backend: init/open, HEAD, status, log; the local-only
                         half of Git (§3.4), never pack/index/fsck/upload-pack
internal/identity/       ML-DSA-87 authentication + Ed25519 BEP-44 discovery keys,
                         got1/got2 ID encode/decode and explicit migration
internal/snapshot/       schema v2 + gated legacy v1, canonical marshal,
                         ML-DSA-87 sign/verify, ref/artifact validation
internal/chunk/          content-addressed chunk plan, pack building, publish-side verify
internal/artifact/       staging dir, artifact hashing, torrent metainfo creation
internal/torrentx/       anacrolix client config (seed/download), info-hash, peer add
internal/pointer/        Resolver interface + file implementation
internal/dhtx/           BEP-44 item publishing/resolution, peer discovery (M7)
internal/state/          publisher state + client cache state (sequence, digests, artifacts)
internal/publish/        plan → chunk → verify → metainfo → sign → seed → pointer
internal/fetch/          resolve → verify → download chunks → index-pack → fsck → mirror
internal/helper/         remote-helper protocol loop (transport-independent, testable)
```

Dependency direction: `cmd` → `internal/{helper,publish,fetch}` → `{gitx,snapshot,artifact,torrentx,pointer,state,identity}`. No package imports `cmd`.

The M20+ daemon plan adds a versioned `proto/gotd/v1` control API, a small client/supervisor layer, and a shared transfer engine below fetch/publish/seed. It does not move Git checkout authority into the daemon or send BitTorrent payload through gRPC; the detailed ownership and cache boundaries are normative in [`docs/plan/daemon.md`](plan/daemon.md).

## 3. Contracts

### 3.1 Trust verification order (fetch, authoritative)

1. Snapshot v2 signature against the ML-DSA-87 public key in the signed `publicKey` field, using the v2 domain; SHA-384 of that key must match the got2 repository commitment. Legacy v1/Ed25519 authentication is refused unless `GOT_ALLOW_LEGACY_ED25519=1` is explicitly set for migration.
2. `repository` field matches the requested ID; `format` known. The Ed25519 discovery key embedded in got2 authorizes BEP-44 routing only and is never a snapshot trust anchor.
3. Sequence monotonicity vs cached highest valid sequence; equal sequence ⇒ digest must match, else fatal.
4. Per artifact (one chunk): info-hash matches snapshot, `sha256` + `size` match the downloaded bytes.
5. Every chunk is `git index-pack`ed into the staging mirror (a thin pack is refused: chunks never reference objects outside themselves), then `git fsck --strict`; applied refs must equal the signed `refs` map exactly.
6. Only then serve `upload-pack` to Git.

### 3.2 Snapshot v2 (normative for this repo)

```json
{
  "format": 2,
  "repository": "got2<base32>",
  "sequence": 1,
  "objectFormat": "sha1",
  "head": {"ref": "refs/heads/main", "oid": "<40 hex>"},
  "refs": {"refs/heads/main": "<40 hex>"},
  "artifacts": [
    {"kind": "git-pack", "role": "base", "infoHash": "<40 hex>",
     "sha256": "<64 hex>", "size": 1234, "creationToken": 1},
    {"kind": "git-pack", "role": "base", "infoHash": "<40 hex>",
     "sha256": "<64 hex>", "size": 4321, "creationToken": 1}
  ],
  "previous": null,
  "upstream": null,
  "publishedAt": "2026-11-27T00:00:00Z",
  "extensions": {},
  "publicKey": "<base64 ML-DSA-87 public key>",
  "signature": "<base64 ML-DSA-87 signature>"
}
```

- Canonical input = deterministic `encoding/json` output for the struct with `signature` set to `""`, prefixed with `got/snapshot/v2\x00`. Map keys are sorted, HTML escaping is disabled, the encoder's trailing newline is removed, and no other trailing whitespace is added.
- Signature is deterministic ML-DSA-87 over that byte string with the repository authentication private key. `publicKey` is part of the signed input and must decode as ML-DSA-87; its SHA-384 digest must equal the commitment in `repository`. A substituted key therefore fails before it can become a movable trust root.
- `publishedAt` is informational; freshness is `sequence` only.
- `previous` = lowercase hex SHA-256 of the previous snapshot's canonical bytes (chain for audit), `null` for the first.
- Unknown `format` or non-empty unknown top-level keys ⇒ reject (extension data must live under `extensions`).

**Legacy compatibility and migration.** Snapshot v1 retains its original schema (no `publicKey`), canonical bytes, `got/snapshot/v1\x00` domain and Ed25519 signature so archived got1 publications remain decodable. Network acceptance of v1 requires `GOT_ALLOW_LEGACY_ED25519=1`; this is a temporary migration override, never a fallback after v2 verification failure. New publications are always v2/ML-DSA-87. Fresh `got init` creates got2. Ordinary `got init` on an existing got1 repository does not rotate it; `got init --post-quantum` explicitly retains its Ed25519 discovery key, adds a fresh ML-DSA-87 key, writes the got2 key pair without deleting the legacy recovery file, and continues the publication sequence under the new got2 ID. The new ID must be shared with consumers.

### 3.2a Pointer v1 (normative for this repo)

```json
{
  "format": 1,
  "repository": "<got1 or got2 repository ID>",
  "sequence": 3,
  "snapshot": "snapshots/3.json",
  "snapshotSha256": "<64 hex, canonical digest>",
  "artifacts": [{"infoHash": "<40 hex>", "torrent": "staging/3/got-3.bundle.torrent"}],
  "peers": ["127.0.0.1:6881"]
}
```

- The pointer is the only mutable object; it is rewritten on every publication and written *last*, after the artifact is staged, hashed, and seeding.
- `snapshot`/`torrent` are relative to the pointer's directory, or absolute when the pointer lives outside the state tree. They are hints only: the snapshot signature and the signed `sha256`/`size`/`infoHash` remain authoritative, so a hostile pointer cannot inject content.
- `peers` are explicit peer addresses. MVP has no swarm discovery, so an empty or absent peer list is a hard fetch error, and non-loopback peers are rejected (a future DHT resolver replaces the peer list, not the trust model).
- Unknown top-level keys ⇒ reject. `format` must be 1, `sequence` ≥ 1, at least one artifact link, at most 64 peers.

### 3.2b Fetch safety properties (normative)

- **Helper environment hygiene.** Git exports `GIT_DIR` (and may export other repository-locating variables) to remote helpers. `internal/gitx` strips `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`, `GIT_COMMON_DIR`, `GIT_NAMESPACE`, `GIT_PREFIX`, `GIT_QUARANTINE_PATH` from every child environment, so cache mirrors are never silently written into the client's repository.
- **One fetch per repository at a time.** A single `git clone` invokes the helper more than once; concurrent fetches take an exclusive `flock` on `<cache>/repos/<id>/lock` and build into `mirror.git.new-<pid>`, so a losing fetch can never install an empty mirror.
- **Mirror swap is reversible.** A verified staging mirror replaces `mirror.git` by rename; on failure the previous mirror is restored and the client state is not advanced.

### 3.2c Magnet v1 (normative for this repo)

A pointer file is a side channel: someone has to hand it over, and it is rewritten on every publication. Magnet v1 removes it from the share path by making the **snapshot itself** the addressable object — published as its own single-file torrent, so the info-hash of those exact bytes *is* the locator. Nothing mutable is transmitted, so a link never goes stale in transit and no publisher-hosted service has to exist.

**Snapshot torrent.** Every publication additionally stages one single-file v1 torrent whose sole content is the snapshot document:

- name `<repoID>.<sequence>.snapshot.json` (repository ID as defined in §1.2 item 2), fixed piece length `artifact.PieceLength` (256 KiB), same metainfo builder and bounds as bundle artifacts;
- the seeded bytes are byte-identical to `snapshots/<sequence>.json` — the exact encoding the signature was computed for;
- its info-hash cannot appear inside the snapshot (self-reference is impossible): it is the magnet's `xt`, and it is recorded in publisher state so `got serve` re-seeds the same torrent after a restart;
- metainfo lives at `<git-dir>/got/staging/<seq>/<repoID>.<seq>.snapshot.json.torrent`.

**URI.**

```
magnet:?xt=urn:btih:<40 hex snapshot info-hash>&dn=<repoID>.<seq>.snapshot.json&xl=<bytes>&x.pe=127.0.0.1:51413
```

- `xt`: exactly one, `urn:btih:` only, 40 hex digits or 32 base32 characters; accepted forms are normalised to lowercase hex. `urn:btmh` and any other scheme ⇒ reject (this build supports v1 torrents only, §6).
- `x.pe`: zero or more parameters naming seeder listen addresses (cap 64), each validated by the same dialability policy as pointer peers. Present hints are dialed directly and never require the DHT. A link with no `x.pe` names its swarm by info-hash alone and resolves through the DHT, `tr=` trackers, or the default tracker set (§9.3 and [`plan/tracker.md`](plan/tracker.md)). Only when DHT and trackers are both disabled is a peerless link refused at source construction with the `dhtx.ErrDiscoveryOff` remedy. No peer answering is an availability failure, never an integrity one. `got publish` still prints its own address as `x.pe` — the hint is an optimisation that saves the lookup, not a requirement.
- `dn` and `xl` are optional cross-checks only: when present they must equal the fetched snapshot torrent's name and byte length.
- Unknown parameters — `ws`, `as`, `xs`, `kt`, `so`, and anything else unnamed — ⇒ reject with an explicit "not supported in magnet v1" error. This build has no webseed or discovery service, and silently ignoring the parameter would promise reachability the client cannot deliver. `tr` was on this list until the tracker milestone honoured it ([`plan/tracker.md`](plan/tracker.md)); the rest are still refused, with the same error text.
- The whole URI is bounded at 64 KiB; up to 32 `tr` hints are accepted. The parser percent-decodes once and rejects malformed escapes and a repeated `xt`.

**Resolution order** (extends §3.1; the trust anchor is unchanged — signature plus signed digests, nothing else):

1. Parse the magnet strictly (§3.2c rules). The link carries an info-hash and optional peer hints, no content.
2. BEP-9 metadata exchange against the peers the locator names — the `x.pe` hints, or the peers DHT/tracker discovery answers for that exact info-hash when the link names none (§9.3): obtain the snapshot torrent's info dict and validate it with the same bound/single-file/piece-length checks used for artifacts, plus the `<repoID>.<seq>.snapshot.json` name pattern.
3. Download the snapshot file; its integrity against `xt` is guaranteed by the torrent piece hashes, so bytes and locator are bound.
4. Decode strictly, then §3.1 steps 1–2: verify snapshot v2 over canonical bytes with its ML-DSA-87 key, bind that key to the got2 commitment, then check `format` and `repository`. Legacy v1 uses its unchanged Ed25519 path only under the explicit migration opt-in.
5. Cross-check the torrent name and length against the *verified* `repository` and `sequence` (a renamed snapshot torrent fails here even if it parses), plus `dn`/`xl` when present.
6. For each signed artifact: BEP-9 metadata exchange for its info-hash from the same peers — or from the discovery answer for that hash when the link named none — `checkArtifactMetainfo` (info-hash and length against the signed descriptor), download, `sha256`/`size` verification, then §3.1 steps 3–6 unchanged.

Consequences that are the point of the design:

- A hostile magnet can only cause a client to fetch bytes that fail steps 3–6. Its power is choosing *which* content is requested and wasting the client's time, never injecting content or replaying an older one (`sequence` monotonicity is untouched).
- Peer hints are transport metadata: swapping them re-points a fetch at a different peer, which cannot change what the client accepts.
- Nothing here is a discovery mechanism. Magnet v1 shares an existing torrent with someone who already has the link.

**Offline re-resolve.** A verified snapshot is cached under `<cache>/repos/<repoID>/snapshots/<seq>.json` and the magnet info-hash is recorded in the client state. Re-resolving a known magnet whose peers are gone reports the cached snapshot explicitly as `cached` (never as fresh), so a link that resolved once keeps describing what was verified.

### 3.2d Chunked object artifacts (normative for this repo)

A publication used to be one immutable Git bundle. That made freshness cheap and reuse impossible: a bundle's bytes depend on the whole repository, so any commit — and any fork — produced a new file, a new info-hash, and a full re-publication of every object. A swarm therefore could not carry two versions of one project, and a fork shared nothing with its upstream.

A publication is now a **set of content-addressed chunk torrents**:

- **Chunk = one self-contained Git pack.** Chunk bytes come from `git pack-objects --stdout` over an explicit object list, with every source of local variation pinned (`--no-reuse-object --no-reuse-delta --window=10 --depth=50 --threads=1`, `pack.compression=6`, `core.compression=6`). Reusing a publisher's already-compressed data would make the same object publish as different bytes in a repository that stores it differently; pinning the settings is what makes chunk bytes a pure function of the object set. Chunks are never thin packs: a chunk must be indexable on its own.
- **Attribution decides the plan.** Commits are walked in parents-before-children order (`git log --topo-order --reverse --raw -t --root --diff-merges=first-parent`); each object belongs to the first commit whose root tree, first-parent diff, or own id introduced it. A chunk is a run of consecutive commits, closed when it reaches `MinBytes` (1 MiB) *and* the commit id's leading hex digit is a boundary value (one commit in four), or unconditionally at `MaxBytes` (64 MiB). Boundaries therefore depend on content, not on position: inserting commits only re-cuts the chunks they land in.
- **One documented exception.** The final chunk of a publication is closed because the walk ended. A fork appending commits to that tip regroups it, so exactly that chunk (per enclosing branch tip) is re-cut on a fork. Every other chunk is reused byte-for-byte.
- **Object coverage is complete and Git-owned.** Annotated tag objects and any object the per-commit diffs did not claim (a merge's side-branch trees already attributed elsewhere stay where they are) fall into a final remainder chunk, so `git rev-list --objects` over the published refs is fully covered.
- **Name = content address.** `chunk-<sha256 of the pack bytes>.pack`. Because a v1 info dict covers name, length and piece hashes, two repositories that produce the same chunk bytes publish the *same torrent*, with the same info-hash. That — not merely byte equality — is what lets one holder seed another repository's clone. Byte-identity across engines was investigated and is not pursued: the same object set packed by canonical git and by the built-in engine differs from the twelfth byte onward because the encoders order entries differently (git sorts ascending by type then size, go-git's encoder sorts blobs first), and making the bytes match would mean re-implementing pack-objects' delta-selection heuristics version by version — brittle research with no user-visible payoff, since every pack either engine produces verifies through the other (the cross-engine test in `internal/gitlocal/crossengine_test.go`) and a publication always signs the digests its own engine produced. The practical consequence stays: a fork seeds its upstream's chunks only when it publishes with the same engine.
- **Snapshot artifact list.** One artifact per chunk: `{"kind": "git-pack", "role": "base", "infoHash", "sha256", "size", "creationToken"}`, in plan order. `role` is always `"base"` — snapshots v1 and v2 carry full chunks only, and a `"delta"` role is refused (§1.2 decision 3). `MaxArtifacts` (snapshot and pointer) is 4096, so a repository of thousands of chunks is still publishable while the snapshot stays inside its 1 MiB cap.
- **Publish order.** Plan → build → `git index-pack` every chunk into a throwaway mirror and `git fsck --strict` + ref equality (publisher-side twin of §3.1 steps 5–6) → stage into the content-addressed data directory → sign → seed chunks and the snapshot together → write state → write pointer last. Nothing signed may name bytes that are not already staged and verified.
- **Reuse.** Staging is idempotent per content address: a chunk already present with a matching size and `.torrent` is reused, never rewritten, and the same info-hash is derived again. A re-publication of unchanged refs therefore stages and seeds the same torrents as before.
- **Client side.** Chunks download into `<cache>/chunks/` — one store shared by every repository in that cache root, because the signed `sha256` and content-addressed name make a cached chunk either the right bytes or a rejectable corruption. Cloning a fork after its upstream therefore transfers only the chunks that are actually new.
- **No manifest of offsets.** Chunks are whole packs, so a consumer needs no object→chunk map and no byte reassembly: it indexes packs and canonical Git resolves objects across them. That keeps snapshot bytes bounded by the chunk count, which is the trade-off this design accepts.

Rejected alternatives:

- *Fixed-offset splitting of one bundle*: a single insertion shifts every later offset, so nothing is reused — the exact defect being fixed.
- *Content-defined chunking over a concatenated object byte stream*: needs a second, got-owned object serialisation and a rolling hash, and would have to reimplement object framing that canonical Git already provides. Attribution + per-chunk packs get the same reuse with Git as the only object authority.
- *Delta bundles between sequences (M8)*: helps a single writer's own history, but gives a fork nothing to seed — the prerequisite chain belongs to the upstream, not to the fork. Decided in §1.2 decision 3: the delta role was removed from snapshot v1.

### 3.3 Cache and publisher layouts

```
<cache>/repos/<repoID>/state.json            # highest verified sequence + snapshot digest
<cache>/repos/<repoID>/snapshots/<seq>.json  # last valid descriptor per sequence
<cache>/repos/<repoID>/mirror.git            # verified bare mirror used by upload-pack
<cache>/chunks/chunk-<sha256>.pack           # content-addressed chunk store, shared by
                                             # every repository in this cache root
<cache>/magnets/<snapshotInfoHash>/          # snapshot torrent data dir (magnet path)
<git-dir>/got/keys/repository.mldsa87.pem     # 0600 got2 key pair, never exported
<git-dir>/got/keys/repository.ed25519        # retained only after explicit got1 migration
<git-dir>/got/state.json                     # publisher sequence, chunk list, ref snapshot
<git-dir>/got/data/chunk-<sha256>.pack        # seeding data dir: every chunk plus
<git-dir>/got/data/<repoID>.<seq>.snapshot.json  # this publication's snapshot document
<git-dir>/got/data/<name>.torrent            # metainfo next to each seeded file
<git-dir>/got/scratch/<seq>/                 # plan/build/verify workspace, removed after
<git-dir>/got/snapshots/<seq>.json           # snapshot document kept for audit
```

`GOT_CACHE` overrides `<cache>` (`$XDG_CACHE_HOME/got` default).

The M20+ local daemon reuses these exact locations: publisher torrents are
seeded in place from `<git-dir>/got/data`, and pulled artifacts from the
existing `<cache>`; no second local publisher cache is introduced. Only a
remote daemon adds a persistent server-local cache for its own mirrors and
seed/recovery state. Those remote paths are never client-local paths. The
registry, recovery, retention, and prune coordination rules are specified in
[`docs/plan/daemon.md`](plan/daemon.md).

### 3.4 Local Git operations: the go-git backend (normative for this repo)

`got` is a Git client for its user, not only a transport for a verified mirror. The user-facing
requirement is that the everyday local Git vocabulary works without a `git` binary on `PATH` —
init, status, add/commit, branch, checkout, tag, log, diff, remote bookkeeping — so that work
round-trips through ordinary tooling and through canonical `git` afterwards.

That work is done in-process by `github.com/go-git/go-git/v6` behind `internal/gitlocal`. This
**supersedes** two earlier positions: ground rule "never `go-git` in the critical path" and
evidence §4.5 ("`go-git` is optional, not the compatibility backbone"). Both were correct for the
question they answered — *what produces and verifies the published bytes* — and neither is
repealed for that question. The boundary moves, the authority does not.

**The split, and why it falls where it does.**

| Operation | Owner (package, file, symbol) | Why it cannot move |
|---|---|---|
| init, open, HEAD, ref bookkeeping, index, worktree, commit/branch/tag/checkout, status, log, diff, remote bookkeeping, merge, rebase | `go-git` — `internal/gitlocal`: `Init`/`CreateIfMissing`/`Open` (`gitlocal.go`), `(*Repo).Head`/`Status`/`SetIdentity` (`gitlocal.go`), `(*Repo).Add`/`Commit` (`worktree.go`), `(*Repo).Log` (`log.go`), `(*Repo).Branches`/`CreateBranch`/`DeleteBranch`/`Checkout`/`CurrentBranch`/`Tags`/`CreateTag`/`DeleteTag` (`refs.go`), `(*Repo).Diff` (`diff.go`), `(*Repo).Remotes`/`AddRemote`/`RemoveRemote` (`remote.go`), `(*Repo).Merge`/`MergeFastForward`/`RecordOriginTip` (`merge.go`), `(*Repo).Rebase` (`rebase.go`), the tree merge (`threeway.go`) | local-only: no published bytes, no signed digest, and doing it in-process is what makes `got` usable as a client. Merge and rebase decide what a fork's *next* snapshot contains, which is a local decision about history — the published bytes are still packed by the engine row below |
| `pack-objects` (chunk assembly) | `gitops.Ops.PackObjects` — canonical `git` (`internal/gitx/pack.go`) when present, go-git (`internal/gitlocal/backend_pack.go`) when it is not (M18) | chunk bytes *are* a signed content address (§3.2d), so the *producing* engine must be deterministic for a given object list. Canonical git is preferred because it is the reference compressor and because existing publications were named after its bytes; the go-git path exists so a publisher with no `git` installed can still publish. Pack bytes are deterministic per engine, not across engines (M18) |
| `index-pack` | `gitops.Ops.IndexPack` — canonical `git` when present, go-git's pack parser (with a self-contained-pack requirement) when not | it is the acceptance gate for downloaded bytes (§3.1 step 5). The *claim* stays canonically checkable because interop tests still hand the mirror to real `git fsck --strict`; a client with no git can still verify, and a thin pack is refused either way |
| integrity check | `gitops.Ops.Fsck` — canonical `git fsck --strict --no-dangling` when present, otherwise `internal/gitlocal`'s re-hash walk plus the strict content checks (`internal/gitlocal/fsck_strict.go`: tree ordering and raw-name duplicates, zero-padded modes, entry names that resolve to `.git`, commit header grammar, ident and date shape, tag grammar) | the integrity claim in §9.5 is phrased in terms of real `git`, which is why the canonical engine is preferred and why the interop test judges go-git-backed mirrors with real `git`; the built-in check matches git's verdicts — it refuses what `git fsck --strict` refuses and accepts what git accepts, including the shapes git only warns about (a parity test in `fsck_strict_test.go` runs every crafted case past both engines, and the cross-engine test in `crossengine_test.go` makes each engine verify the other's pack) |
| `upload-pack` (wire protocol) | canonical `git` — `internal/gitx/repo.go`: `Runner.UploadPack`, driven by `internal/helper/helper.go` | the helper's contract is "behave exactly like a Git remote" (§3.1 step 6); protocol drift is invisible to `got`'s own tests and visible to every client |
| bundle creation and `bundle verify` (§8) | canonical `git`, alongside `Runner.PackObjects`/`Runner.IndexPack` in `internal/gitx/pack.go` if a bundle format is ever added (no bundle code exists today) | a bundle is a published artifact format, not a local convenience: it carries refs inside the artifact and is verified as one, so it belongs with the bytes `got` signs |
| engine selection | `internal/gitengine` (`Open`) | one place decides which engine answers, so no command can grow its own `git` dependency by accident |
| the rule itself | `internal/gitlocal/boundary_test.go`: `TestGoGitStaysBehindTheBoundary` plus the compile-time `var _ gitops.Ops` assertions | a boundary nobody can violate silently; it fails `make check` on any of the rows above drifting |

Consequences that are the point of the rule:

- **No reimplementation, in either direction.** `internal/gitlocal` may not grow pack writing,
  pack indexing, fsck or a wire protocol; `internal/gitx` may not grow porcelain that go-git
  already provides. A missing capability is a compatibility gap to fix or refuse loudly, never an
  invitation to write a second object layer.
- **One repository format, two readers.** Both backends operate on the same on-disk repository:
  go-git reads and writes what `git` reads and writes, and the verified bare mirror
  (`<cache>/repos/<id>/mirror.git`) stays a plain repository that canonical `git` can use even if
  `got` is deleted (§9.8). No sidecar index, no `got`-specific layout in `.git`.
- **Interop is a hard requirement.** Every operation added to the backend is tested in both
  directions: a repository `go-git` created and wrote must pass `git fsck --strict` and agree with
  `git rev-parse`/`git log`, and a repository canonical `git` wrote (including a mirror
  materialised from verified chunks) must be readable through it. A go-git compatibility gap that
  breaks a direction is a defect to fix or a feature to refuse loudly.
- **Enforced, not remembered.** `TestGoGitStaysBehindTheBoundary` (`internal/gitlocal`) walks the
  tree and fails `make check` if any package other than `internal/gitlocal` imports go-git, or if
  `internal/gitx` stops running real `git`. The rule in AGENTS.md and this table are the same rule;
  the test is what makes them true after the next refactor.
- **Unsupported inputs stay refused** (§6): SHA-256 repositories, shallow/partial repositories,
  alternates and LFS payloads are rejected loudly by whichever backend opens the repository, with
  the same error surface as today.
- **Supported go-git set is a promise, not a guess.** The porcelain the backend exposes is listed
  here with its interop test as it lands; the go-git compatibility matrix is evidence, not a
  guarantee, so a feature is "supported" only once the test in this repo exercises it. Shipped in
  M15: `Init`, `CreateIfMissing`, `Open`, `Head`, `Status`, `Log`. Shipped in M16 — each with an
  outbound *and* an inbound interop test in `internal/gitlocal/*_test.go`, plus CLI wiring
  (`cmd/got/local.go`) so the vocabulary is reachable: `Add`, `Commit` (including `Amend`),
  `Diff`/`DiffStaged`/`DiffWorktree`, `Show`, `Branches`, `CreateBranch`, `DeleteBranch`,
  `Checkout`, `CurrentBranch`, `MergeFastForward`, `Tags`, `CreateTag`, `DeleteTag`, `Remotes`,
  `AddRemote`, `RemoveRemote`, `Clone` (local paths), `SetIdentity`, and
  `InitOptions{DefaultBranch, Bare}` (§4). Shipped with the fork workflow — each judged by
  canonical git in `merge_rebase_test.go` and end to end in `internal/e2e/fork_test.go`: `Merge`
  (fast-forward when possible, otherwise a three-way merge commit — file-level granularity, so a
  path changed on both sides is a conflict that is refused before anything moves; unrelated
  histories are refused too), `Rebase` (replay of the branch's own commits onto an upstream tip,
  authors and messages preserved, merge commits in the replayed range linearised away,
  already-applied commits skipped, a conflicting replay stops before the branch moves),
  `RecordOriginTip` (the remote-tracking ref a refused pull leaves behind so the rebase remedy
  works immediately), `ResolveCommit`, and `IsAncestor` as a `gitops.Ops` method so publish can
  detect a rewritten public ref. The tests named: `porcelain_test.go` (staging, commits,
  status, branches, checkout, tags, remotes, `.gitignore`), `diffworktree_test.go` (both uncommitted
  diff modes, `show`, amend), `merge_clone_test.go` (fast-forward and non-fast-forward, local and
  bare clone), `merge_rebase_test.go` (merge commits, conflict refusals, rebase replay, skip and
  stop, linearisation — every result handed to canonical git), `open_test.go` (subdirectory
  discovery, SHA-256/alternates/shallow refusal),
  `roundtrip_test.go` (clone round trip), and `internal/fetch/gogit_author_test.go` (a
  go-git-authored repository published and cloned through the canonical-git path).
  Three compatibility gaps are named rather than papered over: go-git creates a branch ref but no
  `branch.<name>` config section; a clone carries no identity of its own because go-git does not read
  the global config, so `SetIdentity` is the documented next step; and `DiffWorktree`/`DiffStaged`
  compare through an in-memory object store, leaving the user's repository without a single loose
  object. All three are tested as they are, so an upgrade that changes one shows up as a failing
  interop test instead of a surprise.
- **The engine speaks got's vocabulary, not go-git's.** Nothing in the exported surface of
  `internal/gitlocal` is a go-git type: operations take and return strings, `time.Time`, and this
  package's own structs (`Commit`, `Branch`, `Tag`, `Remote`, `Signature`, `*Options`). go-git
  appears in unexported helpers only, so the layer above cannot accidentally depend on the
  dependency, and swapping the backend is a change in one package. Interfaces are declared by the
  consumer that needs one (`pointer.Resolver`, `fetch.Source` today); the CLI in M17 consumes
  `internal/gitlocal` directly and declares no new interface, because it needs the whole handle
  rather than a subset.
- **A got repository is updatable by its clients, and a fork is a first-class publisher.** This
  supersedes the earlier position that merge commits are out of scope (the M16 wording kept
  `MergeFastForward` only). The workflow the verbs exist for: `got clone` an upstream, `got init`
  to give the fork its own key and repository id, commit locally, `got publish` — the fork now
  serves its own publication chain while `got pull` keeps tracking the upstream's. When the two
  histories diverge, plain `got pull` refuses (a fast-forward-only update must never invent a
  decision), and the refusal records the snapshot tip as `refs/remotes/origin/<branch>` so the
  remedies work immediately: `got pull --merge` creates a three-way merge commit (ancestry
  preserved, so every existing client keeps fast-forwarding), `got rebase` replays the fork's own
  commits onto the snapshot tip (authors and messages preserved; merge commits in the replayed
  range linearise away; already-applied commits are skipped). The trade-off is stated, not hidden:
  a rebase rewrites the fork's public ref, which strands clients that cloned earlier — ancestry is
  broken and no later content can repair it — so publish detects a non-fast-forward ref move
  against the previous publication's refs (`IsAncestor`) and the publisher is warned before
  sharing. Merging is the compatibility-preserving choice; rebasing is the history-shape choice.
  The merge is file-level: got compares content addresses and never invents a line-level
  resolution, so a path changed on both sides is refused with both sides named. Both engines keep
  every refusal before any mutation, and every result is judged by canonical git (`git fsck
  --strict`, parent order, subject and author agreement) in `merge_rebase_test.go` and end to end
  in `internal/e2e/fork_test.go`.

## 4. Milestones

Each milestone is done only when its tests run green against real binaries (`git`, loopback torrents).

| # | Milestone | Deliverable | Acceptance |
|---|---|---|---|
| M0 | Scaffold | `go.mod`, package skeleton, `Makefile`, `AGENTS.md`, git history | `make check` green |
| M1 | Identity + snapshot | key gen/load, repo ID, canonical marshal, sign/verify | unit: round-trip, tamper/omission/wrong-key/unknown-format rejection, canonical determinism |
| M2 | gitx | rev-parse/bare detect, ref allowlist + `check-ref-format`, pack-objects/index-pack, ref reconciliation | unit against throwaway repos; secret/hook/unreachable-object exclusion test |
| M3 | artifact + torrentx | staging, sha256, v1 metainfo, seed/download with explicit peers | loopback transfer, sha256 equality, symlink rejection |
| M4 | publish | `got serve/publish`: plan→chunk→verify→metainfo→sign→seed→pointer file | two consecutive publishes: distinct info-hashes, sequence increments, monotonic refs |
| M5 | helper + clone | `git-remote-got`, `got clone`, fetch service | e2e: `git clone got::<id>`, `ls-remote`, `fetch`, `pull --ff-only` against real `git`; `fsck --strict` |
| M6 | updates + hardening | snapshot updates, replay conflict rejection, read-only push error, interrupted-publication safety | e2e update test; rollback/conflict tests; hostile-input tests (traversal, corrupt pack, oversized metainfo) |
| M7 | DHT pointer | Done: `internal/dhtx` publishes a discovery-key-signed BEP-44 item (salt `got/v1`) and resolves `got2…` (plus gated legacy `got1…`) through `anacrolix/dht`, with `get_peers` discovery, republication loops and offline cache fallback | done — `internal/dhtx` loopback tests (put/get, forged + unsigned rejection, rollback, equivocation, cache fallback) and `TestE2EDHTNameOnlyClone` |
| M8 | Deltas — dropped | the delta role and the prerequisite list are removed from snapshot v1; chunk reuse is the incremental mechanism (§1.2 decision 3) | decision recorded and pinned by `TestDeltaArtifactsAreRejected`; the spec's delta acceptance test is superseded; a future delta format requires a new snapshot generation beyond v2 |
| M9 | Docs/release | README, security notes, unsupported-feature errors, `got install` | manual smoke + `make check` |
| M10 | Magnet v1 | snapshot-as-torrent publication, `magnet:` encode/parse, BEP-9 resolve | unit: round-trip + hostile URIs; e2e: `got publish` → magnet → clone over loopback with `git fsck --strict`, forged snapshot behind a magnet rejected, offline re-resolve marked cached |
| M11 | Chunked artifacts (G6) | content-addressed chunk torrents replacing the full bundle: attribution-based plan, pinned pack bytes, chunk store, multi-artifact snapshot/pointer, `index-pack` fetch path | unit: plan determinism, fork keeps upstream chunks, published chunks reconstruct the signed refs; e2e: fork republishes only its own chunks (same info-hashes for shared ones) and a clone completes from an upstream-only seeder plus a new-chunks-only seeder |
| M12 | Full-path e2e (G7) | no new production code: the whole seeding/download path driven end to end on a realistic repository (multiple branches, a nested branch name, annotated tags, multi-chunk binary payload) | `make e2e` publishes repository A, an independent client (separate process, private `GOT_CACHE`) clones it and `git fsck --strict` is clean with every branch, tag object and binary byte reproduced; an update is published and the client `fetch` + `pull --ff-only` lands on the signed head; the same repository clones from nothing but its magnet link; and a re-resolve with the publisher gone still produces an intact copy from the client's cache |
| M13 | Decentralised operation (G8) | serverless discovery per §9: a BEP-44 mutable item mapping `<repoID>` to the newest snapshot, BEP-5 peer discovery plus PEX, uTP, non-loopback peers, `got::<repoID>` as a remote URL, a `GOT_DHT` switch, honest offline and no-peer degradation | §9.10 criteria 1–4 green in `internal/dhtx`, 1/7/8 green in the `e2e` suite over a private in-process DHT relay; 5, 6 and the live probe of 9 open (§9.10 status) |
| M14 | Swarm (G10) | announce/peer-acquisition/serving work above: every holder announces (`swarm.Announces`), peer sets merged per info-hash and capped (`swarm.Normalize`), waiting for peers instead of failing, hybrid serve-while-downloading peer (`torrentx.Peer`), `got seed` for caches | unit: merge/cap/reject, announce cadence + deregistration + failure tolerance, serve-while-downloading sampled while the peer is still incomplete, wait-for-peers, vanished peer, cache scan; e2e: `git clone got::<repoID>` completes with two seeders holding disjoint chunk sets, both asserted on their own per-torrent upload counters |
| M15 | Client Git backend (G11) | `internal/gitlocal`: go-git owns local repository operations (init/open, HEAD, status, log, and the porcelain added later), `internal/gitx` keeps pack/index/fsck/upload-pack; dependency pinned and audited (§3.4) | unit: outbound interop (a go-git-written repository is `git fsck --strict` clean and agrees with `git rev-parse`/`git log`), inbound interop (a canonical-git repository read through go-git), bare-repository status; the boundary test fails `make check` if any other package imports go-git or if `internal/gitx` stops running real `git` |
| M16 | Core local Git operations (G12) | `internal/gitlocal` grows the everyday vocabulary — `Init` with `DefaultBranch`/`Bare`, repository discovery with loud refusal of SHA-256/alternates/shallow, `Add`, `Commit` with `All`/`AllowEmpty`/`Amend`/`Author`, `Diff`/`DiffStaged`/`DiffWorktree`, `Show`, branch create/delete/checkout plus `MergeFastForward` for fast-forward-only merges, tag create/delete, remote add/remove, `Clone` of a local path — and `cmd/got` exposes it as `got init/add/status/commit/log/diff/show/branch/checkout/switch/tag/merge/remote` for exercising it; `internal/gitx` still owns pack/index/fsck/upload-pack, so the published-torrent path is untouched | unit, both directions per operation: `git status --porcelain` agreement (including `.gitignore`), `git rev-parse`/`git log` agreement, `git config`/`git remote -v` agreement, `git cat-file -t` for annotated vs lightweight tags, `git apply` reproducing the target tree hash from a revision patch and the index/worktree state from the uncommitted ones, `git rev-list --count` around `--amend`, `git merge-base --is-ancestor` for the fast-forward boundary, `git fsck --strict --no-dangling` clean outbound, a round-trip `git clone` of a backend-built repository that canonical git then commits into and go-git reads back, and a go-git-authored repository published and cloned through the canonical-git path (`internal/fetch/gogit_author_test.go`); CLI test drives the commands against a real repository checked by canonical git |
| M17 | `got` as a Git client: CLI surface, UX and docs (G13) | `cmd/got` becomes a usable Git client rather than a backend harness: every command has a help topic (`cmd/got/help.go`), reachable as `got help`, `got help COMMAND` and `got COMMAND --help` with exit code 0; one message per failure on stderr; `--no-announce` exists as documented; `got add -A/--all` accepted; README documents the whole workflow and the exit-code contract | unit: every dispatched command has a topic, the two help spellings print the same text, an unknown topic and an unknown command are errors that name the remedy, `--no-announce` parses and disables announcing; `make check` + `make e2e` green with the torrent commands untouched |
| M18 | Git optional: all-in-one client (G1) | `gitops.Ops` becomes the single contract (`internal/gitops`), canonical `git` its authoritative implementation and `internal/gitlocal` a complete second one: pack assembly (`PackObjects`), self-contained pack indexing (`IndexPack`), ref reconciliation, re-hash integrity check, reachability/log/object-size walks, and `internal/gitengine` selecting canonical git when present else the backend, and `got clone` growing a git-free path (`cmd/got/clone_nogit.go`: fetch the verified mirror, then check out from it with the local backend and point `origin` at the `got::` location) so cloning a snapshot no longer requires `git clone`. Ground rule restated: canonical git owns Git *semantics*, not the *requirement*; `upload-pack` (therefore `git clone got://`) stays canonical-only. Docs state the per-engine byte-determinism caveat and that git-on-PATH is a dev/test requirement only | publish and clone run with **no git on PATH**: `internal/fetch/nogit_test.go` (go-git-authored repository, `got publish` + `got clone` with `PATH` scrubbed, mirror then judged by canonical git through an absolute path: refs, annotated tag, `fsck --strict`) and `cmd/got/nogit_test.go` (init/add/commit/status/log/diff/branch/checkout/tag with `PATH` scrubbed) and `cmd/got/clone_nogit_test.go` (`got clone` with `PATH` scrubbed, working copy then read by canonical git through an absolute path); `internal/gitengine` tests pin both the preference and the fallback; `make check` + `make e2e` green with git present |
| M19 | Cross-platform (G2) | darwin/linux/windows on amd64+arm64, build and run: the only two POSIX-only behaviours move behind build tags — `internal/fetch/lock_{unix,windows}.go` (`flock` vs `LockFileEx`, shared half in `lock.go`) and `internal/identity/perm_{unix,windows}.go` (the key-mode gate, which Windows cannot express) — `make cross` compiles all six targets with `CGO_ENABLED=0` and vets the Windows test files from any host, `make check` runs it, a native `windows-latest` CI job builds/vets/tests, release artifacts gain a windows `.zip` with `.exe` binaries, and `docs/platforms.md` records support and test status per target | `make cross` green for all six targets; `GOOS=windows go vet ./...` and `GOOS=windows go vet -tags e2e ./...` clean; unit suite green on macOS locally, on Ubuntu in CI and on Windows in the `windows-latest` job; the Windows lock backend is exercised by the untagged `TestLockRepoSerializes`, and unix-only assertions live in `_unix_test.go` files instead of silently skipping |
| M20 | Daemon contracts and supervisor | versioned Protobuf/gRPC health/control API, durable config/state schema, local detached re-execution, readiness/single-starter handling, `start`/`stop`/`status`, graceful drain | concurrent starters create one daemon; repeated start/stop are idempotent; child exit/timeout are actionable; daemon survives CLI exit and has no idle timeout; Unix and Windows suites pass |
| M21 | Shared transfer engine | explicit seed/fetch ownership shared by fetch, magnet, DHT, publish, and seed; one bounded engine across repositories and storage roots | closing a fetch result leaves a daemon-owned seed alive; two roots transfer concurrently; restart/close/cancel races pass; real loopback Git and torrent acceptance remains green |
| M22 | Registry and persistent seed storage | durable repo registry and CRUD, automatic registration, direct local publisher seeding, pulled-cache recovery, persistent remote cache, coordinated prune | no arbitrary disk scan or duplicate local publisher cache; crash/restart resumes verified content only; remote seed survives client disconnect and daemon restart; prune can quiesce, lock, and resume safely |
| M23 | Default local integration | local auto-start for enumerated transfer/publication operations, daemon jobs, local checkout boundary, `--no-daemon` and helper environment propagation | after the invoking command exits a fresh peer verifies every signed ref; direct mode neither contacts nor stops the daemon; startup failure never silently falls back |
| M24 | Remote control and statistics | explicit operator-started remote CLI, authenticated TLS + Basic control, authorization/throttling/resource bounds, jobs/progress/statistics/logs | real remote topology seeds after disconnect; stopped remote fails without local/SSH auto-start; bad TLS/auth and resource-exhaustion tests pass without secret leakage |
| M25 | Daemon operational acceptance | cross-platform IPC/service integration, schema upgrades/recovery, soak/resource tests, user/security/configuration docs and actual dependency notices | full race/fuzz/vet/Git/torrent gates plus multi-repository concurrent-client soak pass; local IPC ACLs and disk-full/fd exhaustion recovery are tested natively where applicable |
| M26 | Optional authenticated publisher | separately gated `got push` and receive-pack streaming, quarantine/connectivity/atomic ref validation, then normal signed stage/verify/seed/pointer-last publication | real Git push and hostile-protocol tests pass; crash ordering cannot expose unverified refs/pointers; anonymous swarm stays read-only — shipped behind an explicit publisher registration, so an unregistered daemon still refuses every push |

MVP = M0–M6. DHT (M7) is implemented behind `pointer.Resolver`/`fetch.Source` and runs in `make e2e` like everything else, against a private in-process DHT relay rather than the public network, so the suite is deterministic without being less real. §9 is normative for the product claim and is reached through M7 (done) and M13; nothing in §3.1 changed when it landed. M20–M26 are shipped, expanded with ordering, implementation coupling, and acceptance tests in [`docs/plan/daemon.md`](plan/daemon.md).

## 5. Test strategy

- **Real binaries:** every test that claims Git compatibility runs canonical `git`; no mocks of Git.
- **Deterministic network:** torrents over loopback with `NoDHT`, trackers/PEX/uTP disabled, explicit peers (the PoC's proven configuration). DHT tests are separate and tagged.
- **Security tests are first-class:** secret exclusion, rollback, forged signature, path traversal in torrent metadata, symlink rejection, corrupt pack, oversized metainfo.
- **Helper e2e:** build `got` + `git-remote-got` into `t.TempDir()/bin`, prepend to `PATH`, run real `git clone/fetch/pull`.
- **Interop is tested in both directions** (§3.4): go-git-written repositories are checked with real `git` (`fsck --strict`, `rev-parse`, `log`), and canonical-git-written repositories are read through `internal/gitlocal`.
- **No weakening:** a test that cannot run (missing binary, no network) is skipped explicitly with `t.Skip` and a reason, never silently passed.
- **Every target must keep compiling** ([`docs/platforms.md`](platforms.md)): `make cross`
  compiles darwin/linux/windows on amd64+arm64 with `CGO_ENABLED=0` and vets the Windows test files
  (`go vet`, `e2e` tag included), so a POSIX-only syscall fails the gate on any host. Platform code
  is build-tagged (`_unix.go`/`_windows.go`), a test that needs unix-only facilities lives in a
  `_unix_test.go` file or skips with `t.Skipf` and a reason, and only a native `windows-latest` job
  claims *execution* on Windows.
- **Discovery never leaves loopback.** Anything that needs the DHT runs against a private in-process DHT relay (§9.10) instead of the public network, so the deterministic Git path (§3.1) never depends on a public DHT being reachable.

## 6. Out of scope (MVP)

`git push` in the current read-only protocol (explicit error; the optional authenticated publisher extension is planned separately in M26 and is not MVP), private/confidential repositories (daemon authentication does not make public torrents private), shallow/partial clones, alternates, LFS payloads, submodule contents, SHA-256 repositories (explicit error), hybrid/v2 torrents (`urn:btmh` magnets included), bare-export/dumb-HTTP payload, PR protocol (M8+ per spec §8 "First usable release"), tracker/webseed/discovery magnet parameters (no such service ships; `tr=` is honoured since the tracker milestone, [`plan/tracker.md`](plan/tracker.md)), discovery of a repository from its ID alone by a third-party client (got does it through the DHT, M7; magnet v1 has no such field).

---

## 7. Topology: no privileged node

`got` has four roles and none of them is authoritative:

| Role | Holds | Fixed address required? | May refuse service? |
|---|---|---|---|
| Publisher | repository key, chunk data dir, publisher state | no | yes — every node may |
| Seeder / peer | chunks, metainfo, snapshot bytes | no | yes |
| Consumer | cache, verified bare mirror | no | — |
| DHT node | routing table, stored items | no | yes |

Rules that keep the topology flat:

- **Every consumer is a potential seeder.** A verified chunk lands in `<cache>/chunks/` and is immediately servable, so cloning a repository makes you able to serve those chunks. There is no consumer-only tier whose participation depends on an operator.
- **No mandatory well-known endpoint.** Nothing in publish → share → clone requires a name, port, domain, account, certificate or index that someone else controls.
- **Shared infrastructure is unprivileged.** DHT bootstrap nodes (§9.3) are entry points, not authorities: any node may be replaced by another (a friend's, your own), and no bootstrap node can change what a client accepts.
- **Forbidden infrastructure** — rejected rather than tolerated, because tolerating it would make the decentralised claim false: trackers nobody can decline (a publisher-chosen tracker is opt-in and `--no-announce` declines it — [`plan/tracker.md`](plan/tracker.md)), webseeds, HTTP/DNS pointer feeds, relays or proxies in the data path, an "official" seeder, a repository account or key-distribution service, a repository-identity certificate authority, and any central index of repositories. The optional M20+ daemon is a user-operated peer with a control API, not any of these authorities. Its operator-chosen TLS trust and Basic credentials protect only that control channel; they are never required for repository identity or swarm verification.

## 8. Interoperability with other BitTorrent clients

- **The wire format is vanilla.** Every artifact is a single-file v1 (BEP-3) torrent; nothing `got`-specific appears in the metainfo, the peer wire protocol, or the magnet link (`xt`, `dn`, `xl`, `x.pe` only).
- **Keep it that way:** a chunk's name is its content address, so a third-party client holding the same bytes can seed the exact torrent another repository needs. Publishing must never require a `got` peer to leech. A `.torrent` copied out of `<git-dir>/got/data/` is valid on its own.
- **What interoperability does not cover:** `urn:btmh`/v2/hybrid magnets, `tr`/`ws`/`as` parameters (rejected loudly, §3.2c), and `got`'s update semantics — resolving `<repoID>` to the newest signed snapshot is `got`'s job and no other client does it.
- **Confidence boundary:** interoperability is proven on loopback against `anacrolix/torrent` (feasibility §1). Public-swarm interoperability is a release gate (§9.10), not a current claim.

---

## 9. Decentralised operation

The product requirement this section specifies: `got` must support fully decentralised Git usage — no server, peer-to-peer, no dependency on an operator for the user to keep, move or share their own history.

**Status tags.** `[shipped]` = implemented and covered by `make check` / `make e2e`. `[M13]` = decentralised-operation milestone (§4) — still open. (M7, the DHT pointer, shipped; clauses that named it are now tagged `[shipped]`.) A clause tagged `M7`/`M13` is a requirement, not a description: it must be reached before the decentralised claim is made publicly.

### 9.1 The claim, and what it forbids

`got` must be usable with **no server anywhere in the path**: no component that is authoritative, none that must be operated by someone other than the participants, and none whose refusal changes *what* a client accepts — at most *whether* it can fetch. The M20+ default daemon does not remove this requirement: `--no-daemon` retains the complete direct in-process path, and neither the local control process nor an optional remote daemon becomes a swarm dependency or authority.

This is already true of verification and must stay true (see §3.1): the trust anchor is the got2 ML-DSA-87 key commitment plus content addresses, never a service. The share path needs no server either: a magnet that names only an info-hash resolves through DHT discovery (§3.2c), and the repository name resolves through the signed item (§9.3), so peer addresses and pointer files are conveniences that save a lookup, not requirements. What §9.3–§9.4 still guard is the boundary discovery must respect — it decides only *what to request*, never *what to accept* — and what §9.10 leaves open is reachability at scale (NAT, uTP, PEX, non-loopback dialing), not a missing discovery mechanism.

### 9.2 Identity: self-certifying, separated key roles

- `<repoID> = "got2" + base32(ed25519-discovery-public-key || SHA-384(mldsa87-public-key))` (§1.2 item 2) `[shipped]`. The snapshot supplies the ML-DSA-87 public key and the client binds it to this commitment before authenticating content. Legacy got1 embeds an Ed25519 authentication key directly and is accepted only under the migration opt-in.
- **Two keys, separated jobs** `[shipped]`: ML-DSA-87 signs snapshots (§3.2); Ed25519 signs only the BEP-44 mutable item that maps the ID to the newest snapshot (§9.3). No certificate, DNS name or registry entry is an authority, and a discovery signature can never replace content authentication.
- **Rendezvous target** `[shipped]`: `sha1(discovery-pubkey ‖ "got/v1")` (20 bytes). A fixed salt makes the mapping a pure function of the ID and keeps rotatable state out of it.
- **Key loss and rotation:** identity cannot be recovered (nothing can reissue it) and cannot be silently taken over. Explicit got1→got2 migration retains discovery routing but creates a new repository ID that must be shared; it never silently rewrites an existing identity.

### 9.3 Discovery

Three questions, three answers, no server:

| Question | Mechanism | Status |
|---|---|---|
| What is the newest snapshot for `<repoID>`? | BEP-44 mutable DHT item signed by the Ed25519 discovery key (`internal/dhtx.Node.Put`/`Item`) | shipped |
| Who has the bytes for info-hash X? | BEP-5 `get_peers`/`announce_peer` per info-hash, BEP-11 PEX, explicit peer hints | shipped (DHT + hints); PEX M13 |
| How do I reach any node at all? | Any reachable DHT node as bootstrap, configurable | M13 |

- **Mutable item** `[shipped]`: key = Ed25519 discovery public key, salt `got/v1`, target per §9.2, `seq` = snapshot sequence, value = `v1|<40 hex snapshot info-hash>` (ASCII, ≤ 100 bytes). The value is a pointer to bytes and never the bytes themselves: the snapshot is fetched as its own torrent and verified by §3.1, so the item cannot smuggle content.
- **Republication** `[shipped]`: `got serve` re-`put`s the item every 45 min (BEP-44 items expire after ~2 h) and re-announces each held info-hash every 30 min (`swarm.AnnounceInterval`, one constant for every command). Republication is idempotent — same sequence, same signature inputs — so a restarted process converges instead of rewriting history. Both cadences live in code as named constants and here as the single normative sentence, so a doc and a build cannot drift apart.
- **Cross-check is mandatory** `[shipped]`: the item's `seq` and info-hash must equal the fetched snapshot's `sequence` and the snapshot torrent's name `<repoID>.<sequence>.snapshot.json`. A mismatch is fatal: an item may not promise a future it cannot deliver.
- **Implementation notes** `[shipped]`: the item is signed over the BEP-44 signing buffer (salt, `seq`, *bencoded* value) with the Ed25519 discovery key, so a foreign key cannot re-target a valid signature and an unsigned item is never accepted — `errors.Is(err, dhtx.ErrUnsigned)`. Because the library's `get` replies echo a salt-less envelope, verification recomputes the target from the discovery key and checks the signature against it; a wrong salt fails the signature, not a separate field. Two DHT settings are mandatory for correctness and easy to miss: `PeerStore` (nil silently drops `announce_peer`) and `DefaultWant` (empty silently filters every peer value out of `get_peers`), plus a non-zero item expiry (the zero value expires items immediately). The in-memory `Store`/`PeerStore` are provided by `internal/dhtx` for the peer store because the upstream in-memory implementation returns addresses that were never announced. Rollback is decided against the client's verified sequence (`state.Client`), not against the item envelope alone.
- **Who announces** `[shipped]`: every process that holds bytes announces every torrent it holds — `got publish` and `got serve` announce the chunks plus the snapshot document of the publication, and `got seed` announces everything a client cache holds (downloaded chunks and resolved snapshot documents, `internal/seed`). Announcing is driven by `swarm.Announces`, which announces immediately, re-announces on the 30-minute cadence, and deregisters on shutdown.
- **Deregistration** `[shipped]`: stopping a node closes every announce traversal and stops answering, so it stops being handed out and its peer entries lapse. BEP-5 has no `unannounce_peer`, so this is the honest form of leaving: stop refreshing, stop answering. Stated plainly rather than pretended otherwise.
- **Peer acquisition** `[shipped]`: the download path merges three sources per transfer — the peers a locator carried (pointer `peers`, magnet `x.pe`), the peers discovery answers for that exact info-hash, and any peers already known from earlier in the run — through `swarm.Normalize`: validated against the dialability policy, deduplicated, sorted (so the same inputs always yield the same order), and capped at `swarm.DefaultMaxPeers` (64) *after* sorting, so a flooded lookup cannot become an unbounded dial set. Peer sets are computed per artifact info-hash, not once per publication.
- **"No peers yet" is a wait, not an error** `[shipped]`: when a discovery source exists, a transfer starts even with zero peers and keeps polling discovery while it runs (`torrentx.Peer` + `FetchSpec.Discover`), so a seeder that announces late or replaces a vanished one is used without restarting the transfer. Without a discovery source an empty peer set is a caller error that names the remedy (`ErrNoPeers`), because waiting for a peer that cannot arrive is worse than saying so. Every wait stays inside the run's timeout.
- **Not announcing is legal** `[shipped]`: a peer may answer requests without announcing (`--no-announce`, `--offline`, `GOT_DHT=off`). It is then simply not discoverable, which is a legitimate choice for a mirror that does not want to advertise.
- **Off switch** `[shipped]`: `GOT_DHT=off` (or `--offline`) disables discovery entirely. Everything answerable from a hint or the cache keeps working; nothing silently degrades to a server, because there is none to degrade to.
- **Peer addresses are not policy** `[M13]`: the current loopback-only rule is a deterministic-test restriction (§5), not part of the model. It is lifted when §9.10 criteria 1–6 are green — a peer is trusted by what it proves, not by where it lives.
- **`got::<repoID>`** `[shipped, M13]` is a valid remote URL: the helper asks Q1 (the signed item) → Q2 (`get_peers`) → §3.1. Shipped in M7 as the name-resolution half; what stays M13 is peer *transport* at scale (NAT, uTP, PEX, non-loopback dialing).

### 9.4 Trust: hints are not anchors

The anchor set contains exactly two things — **the got2 ML-DSA-87 key commitment** and **content addresses** (info-hash plus signed `sha256`/`size`). Everything else in the path is untrusted input:

| Input | Untrusted for | Authenticated by |
|---|---|---|
| magnet link | which content is requested | torrent piece hashes → snapshot signature |
| DHT mutable item | *that* a snapshot exists, its info-hash, its peers | Ed25519 discovery-item signature **and** ML-DSA-87 verification in §3.1 |
| PEX / peer hints | who is connected | nothing — a peer proves nothing about content |
| peer bytes | content | `sha256`, info-hash, `git index-pack`, `git fsck --strict`, ref equality |
| pointer file (§3.2a) | newest snapshot, peers | §3.1, unchanged |

- **No new verification step may precede §3.1.** Discovery may decide *what to request*, never *what to accept*. Code-review rule: nothing on a discovery path may construct a snapshot, mutate the mirror, or advance client state.
- **Three properties, deliberately separated:**
  - *Integrity* — guaranteed: without the ML-DSA-87 private key no adversary can make a client accept content, refs or objects the publisher did not sign.
  - *Freshness* — monotone per client: `sequence` compared against the client's own state (§3.1 step 3) confines an adversary to *hiding* updates, never to substituting older ones.
  - *Availability* — never guaranteed: nothing serverless can promise that a seeder exists.
- **Split view is accepted.** An adversary can hide a newer publication from you; you then hold the last snapshot you verified — stale but authentic. There is no global "current" to agree with, and inventing one would require a server.
- **Key compromise is identity loss** `[shipped hazard]`. Whoever holds the ML-DSA-87 repository authentication key can publish arbitrary snapshots for that ID, and no CA exists to intervene. Honest controls only: key hygiene (0600, never exported, §1.2 item 8), out-of-band sequence comparison between operators, and rotation to a successor ID — which itself needs the old key, so compromise is unrecoverable by design.
- **Rotation, best effort** `[M13]`: at the old rendezvous target the item value may be `next:<newRepoID>`. It is honoured only when the new repository's snapshot carries `extensions["got.successor-of"] = "<oldRepoID>"` and verifies. Both halves are signed, so a rotation cannot be forged: an attacker holding neither key cannot redirect, and one holding both does not need to.

### 9.5 Threat model (normative)

Adversaries are classified by capability, not by role name, because in a serverless system the same
peer is sometimes honest and sometimes not. `docs/decentralization.md` §9 is the user-facing
version of this table.

| Adversary | Can | Cannot |
|---|---|---|
| **Malicious peer** (serves bytes) | serve wrong/truncated/slow bytes; lie about what it has; drop connections mid-transfer; advertise itself as a seeder; learn the addresses of peers it meets | pass the signed `sha256`/`size` or the info-hash; change object contents (`git index-pack`, `git fsck --strict`); change which refs are applied (they must equal the signed map); cause writes outside the cache and staging mirror; exceed the metainfo/artifact/peer bounds |
| **Malicious network** (on-path, MITM) | drop, delay, reorder, block; observe that a given info-hash is being fetched; correlate addresses; replay old bytes | alter bytes undetected; forge a snapshot without the ML-DSA-87 repository authentication key; push a client below the sequence it already verified; prevent cache-only work |
| **Malicious DHT node / eclipse** | refuse to store or return an item; return dead, slow or hostile peers; surround a victim with hostile neighbours; hide an update | forge the mutable item (signed with the Ed25519 discovery key); forge the ML-DSA-87 snapshot it points at; change the sequence a client accepts; read the victim's cache or keys |
| **Compromised publisher key pair** | sign arbitrary snapshots for that repository ID; keep doing so until the operator rotates | affect any other repository ID; be detected by the protocol — detection is out of band only |
| **Malicious consumer** | download and re-host anything published; enumerate peers; withhold its own seeding | write anonymously to the swarm; use receive-pack without the separate M26 endpoint and per-repository authorization (current `git push` errors); forge a publisher signature with Basic credentials; decrypt anything (nothing is encrypted); revoke a copy |
| **Local attacker (same machine)** | read or modify the cache, keys and mirror | nothing is promised here: file permissions (`0600` key, `0700` dirs) are the only control, and privilege separation is out of scope |

Invariants that must hold for every row (each maps to a test in §5, §9.10):

1. **Integrity is absolute.** No adversary without the repository key can make a client accept
   content, refs or objects the publisher did not sign.
2. **Freshness is monotone per client.** An adversary may hide newer work, never substitute older
   work. Rollback and equal-sequence conflicts are fatal (§3.1 steps 3, 4).
3. **Availability is best effort.** No row may be *reported* as an integrity failure, and an
   integrity failure may never be downgraded to a retryable one.
4. **Discovery is powerless.** No adversary's input may become a verification step (§9.4).
5. **No confidentiality, no access control.** Publishing is public and irreversible in the sense
   that a published sequence stays verifiable forever; the protocol must not imply otherwise.

**Residual risks, accepted explicitly:** an eclipse or a withholding publisher leaves a consumer
stale; a stolen key is unrecoverable; traffic analysis reveals who fetches what; a swarm with no
seeder serves nothing; and no takedown or revocation mechanism exists, by construction.

### 9.6 Transport

- **Standard v1 BitTorrent** `[shipped]`: BEP-3 metainfo, TCP, single-file torrents, one torrent per chunk plus one per snapshot. `[M13]`: enable uTP (BEP-29) and PEX (BEP-11), keep webseeds off; tracker announce shipped with the tracker milestone ([`plan/tracker.md`](plan/tracker.md)) and stays off unless a publication or its operator names one.
- **Symmetric peers** `[shipped]`: `got serve` seeds and dials with equal standing. A consumer that verified chunks serves them while the rest of the publication is still arriving: the fetch path runs one hybrid peer per data directory (`torrentx.Peer`) that downloads what it lacks and uploads what it has, so a clone is a contribution. `got seed` extends the same behaviour past the process that downloaded. No privileged network-server role exists. M20+ adds a persistent daemon *process* with the same ordinary peer standing; it owns seeding and local/remote control lifetime, not repository truth or preferential protocol authority.
- **NAT** `[M13]`: outbound alone is enough to consume; seeding across NAT needs a mapped port (UPnP/NAT-PMP when available) or an announced `implied_port`. **Relays are excluded** — a relay is a server in the data path. Stated plainly: behind a symmetric NAT a node can fetch and cannot be dialled.
- **A known peer always works** `[shipped]`: given an explicit address there is no discovery prerequisite. §9 keeps that property, so a two-node deployment never needs a third party.

### 9.7 Failure modes

| Failure | Detection | Required behaviour | Status |
|---|---|---|---|
| No DHT node reachable, cache empty | discovery timeout (default 15 s) | non-zero, names `GOT_DHT` and the magnet/`--peer` remedy; never a silent success | M13 |
| DHT reachable, nobody has the info-hash | `get_peers` returns nothing before timeout | non-zero: "no peers for <infohash>"; suggest the magnet or `--peer` | M13 |
| Item expired, or missing while cache holds a snapshot | item `seq` older than cached sequence / item absent | serve the cached highest verified sequence, label `cached true`, warn once | shipped |
| Item promises an info-hash whose snapshot has another sequence | mandatory cross-check (§9.3) | fatal | shipped |
| Publisher offline, cache intact | resolve fails, cache hit | succeed offline, report `cached true`, make no freshness claim | shipped |
| Publisher offline, cache empty | resolve fails, nothing cached | non-zero with remedy text | shipped |
| Peer disconnects mid-chunk | connection closed / piece timeout | re-fetch remaining pieces from other peers; drop a peer only after 3 distinct corrupt chunks | shipped for the re-fetch (`TestFetchSurvivesAPeerDyingMidTransfer`); the 3-corrupt-chunk drop rule stays M13 |
| Peer serves corrupted or forged chunks | `sha256` mismatch | discard the bytes, drop that peer, retry elsewhere; all peers exhausted ⇒ non-zero naming the peers | shipped (loopback) / M13 (swarm) |
| A peer disappears mid-transfer | connection closed / no progress | the remaining peers keep serving; discovery is still polled, so a replacement is dialled without restarting the transfer | shipped |
| Announcement reaches no DHT node | `put`/`announce` error | log one line naming `GOT_DHT_BOOTSTRAP`, keep publishing/serving; retried on the next cadence | shipped |
| No peers for one chunk while others are available | `get_peers` empty for that info-hash | non-zero naming the chunk and its info-hash, or serve from cache; never reported as an integrity failure | shipped |
| Forged snapshot, wrong key, unknown format | signature / format check | fatal, no retry, no fallback | shipped |
| Rollback (lower sequence) | sequence monotonicity | fatal | shipped |
| Equal sequence, different digest | digest comparison | fatal | shipped |
| Publisher crash between staging and state/pointer write | new sequence absent from state | previous publication stays the newest resolvable one; nothing signed names unstaged bytes (§3.2d) | shipped |
| Clock skew or wrong wall clock | none needed | no effect: `publishedAt` is informational, freshness is `sequence` | shipped |
| Disk full or I/O error during fetch | staging failure | staging mirror discarded; verified mirror and client state untouched | shipped |
| Symmetric NAT, inbound blocked | no inbound peers | can fetch, cannot be dialled; `got serve` warns | M13 |
| All seeders gone for one chunk | chunk-store miss | non-zero naming the missing chunk and its info-hash | shipped |

Two rules bind every row: **fail closed** (cache, client state and mirror unchanged) and **never confuse classes** — an availability failure must not be reported as an integrity failure, and vice versa.

### 9.8 Offline behaviour

- **The cache is authoritative for what you verified** `[shipped]`: verified snapshots, chunks and the bare mirror are permanent local state. Verified data never expires locally — no lease, no TTL, no renewal, no "recheck online".
- **Offline is a first-class mode, not an error path** `[shipped]`: `got clone --pointer/--magnet` served from cache, `got resolve … cached true`, and `git clone <cache>/repos/<id>/mirror.git` all work with no network at all. The mirror is a plain bare repository, so the last verified state stays usable by canonical `git` even if `got` is removed.
- **No phone-home** `[shipped]`: no telemetry, no update check, no version ping, no counter, no licence server. `got` performs network I/O only when publishing/seeding, when explicitly fetching from a hint, or (`M13`) when resolving through DHT that the user enabled. `[M20+]`: the explicitly enabled persistent daemon continues protocol seeding/announcement traffic after commands exit; local control IPC is not phone-home, and no telemetry is added.
- **Air-gapped behaviour is quiet and bounded** `[M13]`: with `GOT_DHT=off` and no hints, commands answerable from cache are answered with `cached true`; the rest are refused with a remedy inside the discovery timeout — never an indefinite hang.
- **Restart-safe** `[shipped]`: publisher state persists the item's sequence and signing inputs, so `got serve` after a reboot republishes the same item instead of inventing a new one. `[M20+]`: the daemon additionally recovers every registered verified publisher/cache seed and persists its remote cache; no restart resets sequence, invents content, or requires the original client to reconnect.
- **Nothing to expire means nothing to revoke** `[shipped]`: offline copies stay valid forever, superseding a snapshot is advisory, and the only real revocation is a new key under a new `<repoID>`.

### 9.9 Non-goals, and why each is rejected

| Candidate | Why it is not in the model |
|---|---|
| Trackers, webseeds, HTTP/DNS pointer feeds | each is a server in the discovery or data path, i.e. a party whose refusal or cooperation decides reachability. An optional publisher-chosen tracker arrived with the tracker milestone ([`plan/tracker.md`](plan/tracker.md)): chosen, declinable with `--no-announce`, and never an authority over verification |
| Relay / TURN-style proxying | moves payload through someone else's node — the definition of a server in a peer-to-peer claim |
| An "official" seeder or mirror | reintroduces an operator the user must trust for availability |
| Repository accounts, global registration, key distribution service | creates an identity authority next to the self-certifying key; M20+ local registry entries and remote Basic users are only daemon operation/storage records, never repository identities or a global repository index |
| Private swarms via MSE/encryption (BEP-27) | encryption is not access control; it would imply a confidentiality promise the design does not make |
| DHT PR inbox / multi-writer gossip | not needed for read-only replication; a separate milestone (feasibility §8) with its own spam and replay semantics |
| v2 / hybrid torrents (`urn:btmh`) | v1 is the widest-compatibility choice; rejected loudly rather than half-supported (§3.2c) |
| Anonymity layers (Tor, I2P, VPN) | compatible but unsupported: no trust decision depends on an address, so a user may carry `got` over any transport that carries TCP |

### 9.10 Acceptance criteria (promotion gates)

`make e2e` stays loopback-deterministic (§5): the decentralised criteria below run in the same `e2e` build (`-tag e2e`), driving real binaries against a private in-process DHT relay on loopback:

1. **ID-only clone**: two nodes, `got publish` on A, then on B `git clone got::<repoID>` with no pointer, no magnet and no `--peer`; `git fsck --strict` clean.
2. **Forged item**: an item at the rendezvous target signed by a foreign key is rejected, non-zero, nothing touched.
3. **Rollback via DHT**: an honest item for sequence 1 shown to a client that verified sequence 3 changes nothing; the stale item is reported.
4. **Eclipse**: the victim's only DHT neighbours are hostile and hide the item; failure is bounded, explicit, and leaves the cache untouched.
5. **Churn**: two seeders, one killed mid-transfer; the clone completes from the survivor without re-downloading verified chunks.
6. **Hostile peer**: one seeder serves corrupted chunks; it is dropped after 3 failures, the clone completes from the honest seeder, and the bad peer is named.
7. **Offline**: network blocked, warm cache — clone, resolve and fetch succeed and say `cached true`.
8. **Bounded failure**: `got::<repoID>` on a cold cache with no network fails inside the timeout with a remedy.
9. **No server**: the suite runs with trackers, webseeds and HTTP feeds unreachable, and fails if the discovery path ever dials one (asserted on config, not on comments). The tracker gates ([`plan/tracker.md`](plan/tracker.md)) dial only the in-process test tracker they spin up themselves.

10. **Multi-seeder swarm (G10)**: a client with only `got2…` clones a publication whose chunks no single seeder holds — one seeder has the chunks a fork reused, another only the chunks the fork added — and both contribute, asserted on each seeder's per-torrent upload counters rather than on success alone.
11. **Every holder announces (G10)**: `got publish`, `got serve` and `got seed` announce every torrent they hold, re-announce on the 30-minute cadence, deregister on shutdown, and log-and-continue when no DHT node answers.

Until 1–11 are green, README, site and `docs/seeding.md` must describe `got` as *local distribution with the full verification chain*, not as a serverless network. Status today: 1, 2, 3 and 4 are green in `internal/dhtx`, 1, 7, 8, 10 and 11 in the `e2e` suite, all on loopback. 5 is green (`TestFetchSurvivesAPeerDyingMidTransfer` kills a seeder off the byte counter, mid-transfer, and the survivor carries the rest), 6 stays open (dropping a corrupt peer after three distinct failures), and 9 is asserted on configuration rather than on a live probe. None of that blocks the G10 claim, and none of it is claimed as done.
