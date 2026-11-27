# `got` — Git Over Torrent

## Feasibility research and technical review

**Research date:** 2026-11-27  
**Verdict:** **Feasible for public, read-only Git replication. Proceed with a narrow MVP.**  
**Recommended implementation:** Go CLI and remote helper, canonical Git for Git operations, `anacrolix/torrent` for standard torrents, and `anacrolix/dht` for signed BEP-44/46 update pointers.

The product is not a transparent replacement for Git's smart wire protocol. BitTorrent distributes immutable files; Git refs and repository exports change. `got` therefore publishes immutable, signed snapshots and resolves a stable repository identity to a new snapshot on every update.

## 1. Feasibility summary

| Requirement | Verdict | Evidence or constraint |
|---|---|---|
| Serve an existing `.git` repository | **Proven** | Native Git exports were created from an existing worktree without copying its private configuration, hooks, or unreachable objects. |
| Standard torrent payload | **Proven locally** | An anacrolix seeder transferred a Git bundle to the independent `veggiedefender/torrent-client`; SHA-256 matched and `git bundle verify` passed. |
| Tracker compatibility | **Proven locally** | The independent client discovered the anacrolix seeder through a local HTTP tracker using the standard compact peer response. |
| Trackerless/DHT operation | **Supported, not end-to-end tested** | The selected libraries implement DHT and PEX. Tests used direct loopback peers for deterministic transfers. Public DHT and NAT behavior remain release gates. |
| Ordinary `git clone`, `fetch`, and `pull` | **Proven locally** | A test `git-remote-got` downloaded a bare export over TCP torrent and bridged to local `git upload-pack`. Clone and fast-forward pull succeeded. |
| Publish updates | **Proven at the snapshot layer** | A second torrent had a different info-hash; ordinary `git pull --ff-only` moved to the new commit. DHT update resolution still needs an end-to-end test. |
| Efficient updates | **Feasible** | A second bare export retained the original pack byte-for-byte. Incremental Git bundles also passed prerequisite verification and fast-forward application. |
| Forks | **Straightforward** | A fork is a normal Git clone plus a new publication identity and an upstream repository link. No central fork registry is required. |
| Pull-request metadata | **Feasible as an extension** | Signed proposal records can reference exact source and target commits and be replicated as torrent artifacts. Submission/discovery is a separate protocol problem, not supplied by BitTorrent. |
| Private repositories and arbitrary push | **Out of MVP scope** | Public torrents provide neither access control nor a write path. Owner publication replaces push to the canonical repository. |

### Confidence boundary

High confidence applies to Git export, torrent transfer, and ordinary Git integration. Medium confidence applies to Internet-scale discovery and update availability. No large-repository benchmark, public-swarm test, NAT test, third-party multi-file-client test, or production security audit was performed.

## 2. Research environment and pinned sources

Tests ran on macOS/arm64 with:

```text
git version 2.56.1
go version go1.27.4 darwin/arm64
```

Downloaded source is retained under `research/sources/`.

| Project | Researched revision |
|---|---|
| `git/git` | `acba8bf9753134d9bde89f94369f775838a8c5fe` |
| `go-git/go-git` | `1405f5a659097d0f264465b4409606bf4a222389` |
| `anacrolix/torrent` | `5548cc3e84b24ed37b503fe0976a7791b79a360f`; tag `v1.63.0` was also inspected |
| `anacrolix/dht` | `a9c967f9d68ba831a8d84ef693eb5766f67f491f` |
| `veggiedefender/torrent-client` | `e0f58e0b16e4a9d1bd889f8cb61d835b8ec13385` |

Production dependencies should be released versions pinned in `go.mod`, not these research branches. The compatible torrent/DHT pair must be tested together. `anacrolix/torrent` `v1.63.0` declares Go 1.26 and a specific `anacrolix/dht/v2` pseudo-version.

Dependency license inventory, for distribution review: canonical Git is GPL-2.0; go-git is Apache-2.0; anacrolix/torrent and anacrolix/dht are MPL-2.0; the educational client is GPL-3.0 and is test-only, not a proposed runtime dependency. The proposed Go CLI executes canonical Git as a separate program rather than importing its source.

## 3. Experiments performed

The isolated proof of concept is under `research/poc/`. It is research code, not the proposed production implementation. Its update pointer is an unsigned local JSON file; this deliberately replaces DHT resolution for deterministic Git/torrent tests.

### 3.1 Safe export from an existing repository

A source worktree was given:

- a local configuration value `secret.value=DO_NOT_PUBLISH`;
- a private hook;
- an unreachable blob with object ID `4c316d3e54792ed2d8412cc25a5c6b75acccfb1a`;
- a branch and an annotated tag.

A new bare export received only `refs/heads/*` and `refs/tags/*`. Checks showed:

```text
PASS: unreachable object 4c316d3e... not exported
PASS: local config and hook not exported
```

A native bundle clone passed the equivalent three checks: no unreachable object, source hook, or source local configuration.

**Conclusion:** never torrent the live `.git` directory. Generate an export from explicitly selected refs.

### 3.2 End-to-end torrent clone through ordinary Git

The test helper implemented Git's `connect` remote-helper capability. It downloaded an allowlisted bare repository from a separate anacrolix seed process, then connected Git to local `git upload-pack`.

Initial result:

```text
Source HEAD:   aad5f85cd467a535aa55453beba2480add668f44
Torrent clone: aad5f85cd467a535aa55453beba2480add668f44
```

The annotated tag and branch were present, and `git fsck --strict` passed.

A second source commit was published as a new torrent:

```text
snapshot 1 info-hash: 37cda9831fd39558a8048fbb69d0f09fe8639bf4
snapshot 2 info-hash: 97eaa408796a794aa0ee81b6a2a63eee8d659c58
```

Ordinary Git then succeeded:

```text
git pull --ff-only
Updating aad5f85..7ca247b
Fast-forward

Source HEAD: 7ca247b295a202e88f882c41e4b8e70a4d1effd5
Pulled HEAD: 7ca247b295a202e88f882c41e4b8e70a4d1effd5
Parent:      aad5f85cd467a535aa55453beba2480add668f44
```

### 3.3 Standard Git access to downloaded files

Two checks avoided the custom remote helper entirely:

1. `git clone --no-local <downloaded-bare-export>` succeeded.
2. Unmodified Git cloned the same export through a static Python HTTP server using Git's dumb protocol. The HTTP log showed successful requests for `info/refs`, `objects/info/packs`, the pack index, and the pack.

This confirms that a correctly generated bare export is useful outside `got`, including as a webseed or static HTTP mirror.

### 3.4 Independent BitTorrent implementation

A full Git bundle was packaged as a single-file BEP-3 torrent. `anacrolix/torrent` seeded it; `veggiedefender/torrent-client` discovered it through a local HTTP tracker and downloaded it.

```text
0566b8c56ea26c43633a6c441169aaf8f47920f6e52e4ecc0a55c1869dc60cce  base.bundle
0566b8c56ea26c43633a6c441169aaf8f47920f6e52e4ecc0a55c1869dc60cce  independent-base.bundle
```

`git bundle verify` reported a complete history and valid refs.

This is direct evidence that the payload is not restricted to `got` peers. It is not evidence of every client's multi-file, v2, or magnet interoperability.

### 3.5 Update efficiency

The second bare export added a pack while retaining the original:

```text
77a2bb40be71152b63b74348ae74ab313c70c87f2ba27cc14826bae83e221bb5  original pack
77a2bb40be71152b63b74348ae74ab313c70c87f2ba27cc14826bae83e221bb5  same pack in snapshot 2
ed5c919f88500f551d13d71e49d5c4c004aedcc52f6de5e091460cdd98e620c1  new pack
```

The default torrent storage nevertheless stored two copies of the retained pack. Stable pack names alone therefore do not implement cross-snapshot reuse.

An incremental bundle was also created and applied to a revision-one clone. `git bundle verify` identified the revision-one prerequisite, the fetch succeeded, and the clone fast-forwarded to revision two.

**Design consequence:** use independently torrented base and delta bundles for efficient updates. Do not rely on default torrent storage to deduplicate changing multi-file snapshots.

### 3.6 Upstream checks run

All listed commands completed successfully. Run each upstream command from that project's directory under `research/sources/`; run the research-helper checks from `research/poc/`.

```sh
# anacrolix/torrent: loopback seeder/downloader paths
GOWORK=off go test . -run '^(TestResponsive|TestResponsiveTcpOnly)$' -count=1

# anacrolix/dht: BEP-44 signatures and put/get paths
go test . ./bep44 ./exts/getput \
  -run '^(TestPutGet|TestVectorMutable|TestVectorMutableWithSalt|TestVerifiedResultRejectsAbsentMutableValue)$' \
  -count=1

# go-git: focused upload-pack checks
go test ./plumbing/transport \
  -run 'TestUploadPackV2(FetchCloneNoHaves|AdvertisementCapabilities)$' -count=1 -v

# Educational client
go test ./... -count=1

# Research helper build/static checks
GOWORK=off go test ./... -count=1
GOWORK=off go vet ./...
```

These are focused checks, not full upstream test suites.

## 4. Source findings

### 4.1 Canonical Git should own Git semantics

Git already has the required offline-transfer primitives:

- A bundle is a pack plus a header containing refs and prerequisites.
- `git clone`, `git fetch`, and `git ls-remote` accept bundle files.
- Incremental bundles use thin packs and explicit prerequisites.
- `git bundle verify` checks format and whether prerequisites exist locally.
- `git bundle unbundle` imports objects through `index-pack`.
- Remote helpers are separate executables, so `git-remote-got` requires no Git fork or patch.
- `git update-server-info` creates `info/refs` and `objects/info/packs` for dumb servers.

Relevant pinned source:

- [Bundle transport in `transport.c`](https://github.com/git/git/blob/acba8bf9753134d9bde89f94369f775838a8c5fe/transport.c#L131-L217)
- [Remote-helper `connect`](https://github.com/git/git/blob/acba8bf9753134d9bde89f94369f775838a8c5fe/Documentation/gitremote-helpers.adoc#L395-L407)
- [Remote-helper `list` and `fetch`](https://github.com/git/git/blob/acba8bf9753134d9bde89f94369f775838a8c5fe/Documentation/gitremote-helpers.adoc#L264-L322)
- [Git bundle documentation](https://git-scm.com/docs/git-bundle)
- [Git bundle-URI design and incremental heuristics](https://github.com/git/git/blob/acba8bf9753134d9bde89f94369f775838a8c5fe/Documentation/technical/bundle-uri.adoc)

Git's own bundle-URI design uses full checkpoints, incremental bundles, prerequisite checks, and periodic compaction. `got` can reuse that model with torrent URIs and signed discovery instead of inventing a second object format.

### 4.2 A bare export has avoidable format edge cases

The PoC initially omitted the empty `refs/` directory after packing refs. Git rejected the directory. Git's `is_git_directory` requires `objects/`, `refs/`, and valid `HEAD`. Torrent file lists do not preserve an empty directory.

A `refs/.keep` placeholder made discovery work but failed `git fsck --strict` as an invalid ref. A valid loose default-branch ref solved it.

[Git's repository checks](https://github.com/git/git/blob/acba8bf9753134d9bde89f94369f775838a8c5fe/setup.c#L402-L450)

This is not a blocker, but it illustrates why bundles are the simpler primary artifact and bare exports should be an optional secondary format.

### 4.3 `anacrolix/torrent` is the suitable Go torrent library

The README and source support the needed data plane: trackers, DHT, PEX, TCP/uTP, webseeds, hole punching, magnets, v2, storage backends, and streaming readers. Its focused loopback tests passed.

Cautions:

- The common `Info.BuildFromFilePath` helper constructs v1 metadata. General v2/hybrid creation and third-party interoperability need separate validation.
- That helper follows a symlink to a regular file before hashing it. `got` must reject symlinks during export rather than assume the library confines reads to the export root.
- Default file storage does not provide repository-aware cross-snapshot deduplication.

[File traversal and piece generation](https://github.com/anacrolix/torrent/blob/5548cc3e84b24ed37b503fe0976a7791b79a360f/metainfo/info.go#L70-L132)

Use BEP-3/v1 for the first release because BEP-46 carries a 20-byte info-hash and v1 has the widest client compatibility. Add SHA-256 for every signed artifact. Evaluate hybrid/v2 later.

### 4.4 BEP-44/46 supplies the missing mutable pointer

A torrent info-hash is immutable. BEP-46 stores a new info-hash in a BEP-44 mutable DHT item signed by an Ed25519 key. The sequence number prevents DHT nodes from accepting older updates.

`anacrolix/dht` includes:

- mutable and immutable BEP-44 items;
- Ed25519 signing and verification;
- DHT `get`/`put` traversal;
- `krpc.Bep46Payload`;
- a `put-mutable-infohash` command and BEP-46 magnet generation.

[BEP-46 publisher implementation](https://github.com/anacrolix/dht/blob/a9c967f9d68ba831a8d84ef693eb5766f67f491f/cmd/dht/put-bep46.go#L30-L69)

Protocol references:

- [BEP-44: arbitrary DHT data](https://www.bittorrent.org/beps/bep_0044.html)
- [BEP-46: updating torrents through mutable DHT items](https://www.bittorrent.org/beps/bep_0046.html)
- [BEP-39: HTTP update feeds](https://www.bittorrent.org/beps/bep_0039.html), useful as an optional fallback model

BEP-44 values may expire after two hours without reannouncement and should normally be republished hourly. Publisher and subscriber daemons must persist and republish the latest signed pointer. Clients must also cache the last valid descriptor for offline use.

BEP-44/46 are Draft BEPs. Ordinary torrent clients can exchange every payload, but most should not be expected to follow `got` updates automatically.

### 4.5 `go-git` is optional, not the compatibility backbone

`go-git` is useful for pure-Go inspection and selected plumbing. The researched branch has upload-pack code and its focused tests passed. Its own compatibility matrix nevertheless lists important gaps, including bundles, dumb HTTP, `update-server-info`, `fsck`, LFS, and several porcelain features. Some matrix entries also lag implementation work, so version-specific tests are necessary.

[go-git compatibility matrix](https://github.com/go-git/go-git/blob/1405f5a659097d0f264465b4409606bf4a222389/COMPATIBILITY.md)

Recommendation:

- invoke canonical `git` with `os/exec`, argument arrays, and no shell;
- require a documented minimum Git version;
- do not use `go-git` in the critical MVP path;
- reconsider it for individual read-only operations only with fixture tests against canonical Git.

A single self-contained binary without a Git dependency is possible, but it is a larger and less compatible product.

### 4.6 The blog client is an oracle, not a dependency

The `blog.jse.li` article is a useful BEP-3 introduction. Its client explicitly lacks multi-file torrents, magnets, non-HTTP trackers, and uploading. It is also GPLv3-licensed. Use it only as an independent test implementation; do not build `got` on it.

[Client limitations](https://github.com/veggiedefender/torrent-client/blob/e0f58e0b16e4a9d1bd889f8cb61d835b8ec13385/README.md)

## 5. Recommended `got` protocol

### 5.1 Identities

- **Repository ID:** stable identifier derived from a per-repository Ed25519 public key.
- **Snapshot sequence:** monotonically increasing signed integer, matching the BEP-44 sequence.
- **Snapshot info-hash:** immutable info-hash of a small metadata torrent for that sequence.
- **Artifact ID:** immutable identifier for a base or delta bundle and its torrent.

One keypair per repository avoids BEP-44 salt and identity ambiguity. Human names and DNS names are aliases only; they are not unique or trusted identities.

A stable remote looks like:

```text
got::<base32-repository-public-key>
```

`got clone` may accept a friendlier `got://` form or BEP-46 magnet and normalize the configured remote.

### 5.2 Artifacts

Use three standard torrent layers:

1. **Base bundle torrent** — a self-contained Git bundle for selected refs at a checkpoint.
2. **Delta bundle torrents** — incremental Git bundles with explicit prerequisites.
3. **Snapshot metadata torrent** — a small signed `snapshot.json` describing the current refs and available base/delta artifacts.

Every artifact is an ordinary single-file torrent. `got` creates, seeds, downloads, and verifies them; an ordinary torrent client can download any one of them without a `got` extension.

The BEP-46 record for a repository points to the current **snapshot metadata torrent**, not to a changing file inside an existing torrent.

A snapshot record contains at least:

```json
{
  "format": 1,
  "repository": "<repository-id>",
  "sequence": 42,
  "objectFormat": "sha1",
  "head": {
    "ref": "refs/heads/main",
    "oid": "<commit-id>"
  },
  "refs": {
    "refs/heads/main": "<commit-id>",
    "refs/tags/v1": "<tag-object-id>"
  },
  "artifacts": [
    {
      "kind": "git-bundle",
      "role": "base",
      "infoHash": "<20-byte-info-hash>",
      "sha256": "<bundle-sha256>",
      "size": 123456,
      "creationToken": 40
    },
    {
      "kind": "git-bundle",
      "role": "delta",
      "infoHash": "<20-byte-info-hash>",
      "sha256": "<bundle-sha256>",
      "size": 4567,
      "creationToken": 42,
      "prerequisites": ["<required-commit-id>"]
    }
  ],
  "extensions": {}
}
```

The signed record must also define canonical encoding, signature bytes, optional tracker/webseed hints, previous snapshot references, and extension versioning. `published_at` may be informational but must not determine freshness; sequence does.

Sign the canonical snapshot with the repository key even though BEP-44 already signs the pointer. This preserves authentication for offline descriptors, HTTP fallback, archived snapshots, and imported PRs. Clients verify:

1. repository public key and snapshot signature;
2. sequence monotonicity and equality with the DHT sequence when DHT is used;
3. torrent info-hash;
4. artifact SHA-256 and size;
5. bundle prerequisites and Git object/ref consistency.

Equal sequence numbers with different snapshot hashes are fatal. A lower sequence than the highest cached valid sequence is rejected unless the user explicitly resets trust state.

### 5.3 Publication

`got publish` performs:

1. Resolve the actual Git directory with `git rev-parse`; support bare repositories and `.git` files used by linked worktrees.
2. Select explicit public refs. Default to heads and tags; never use the live directory as the payload.
3. Read a consistent ref set and create a delta from the previous published ref state. Publish a metadata-only snapshot if only refs moved or were deleted and Git would create an empty bundle.
4. Periodically create a new self-contained checkpoint. Compact old deltas using the same prerequisite model as Git's bundle-URI design.
5. Verify every bundle and its prerequisites; verify the publisher's reconstructed ref set.
6. Write immutable artifacts to staging, hash them, create torrents, and sign the snapshot.
7. Start seeding artifact and snapshot torrents.
8. Publish the BEP-46 mutable pointer **last**, after the corresponding data is available.
9. Persist the sequence and descriptor, retain prior artifacts according to policy, and republish the DHT item hourly.

Published data must be considered permanently replicated. Ref deletion or history rewriting cannot recall objects already downloaded by peers.

### 5.4 Fetch and ordinary Git integration

The initial implementation can reuse the proven local-mirror bridge:

1. `git` invokes `git-remote-got` for `got::<repository-id>`.
2. The helper resolves and verifies the latest snapshot.
3. It downloads only required new base/delta artifacts into a persistent cache.
4. It verifies and applies bundles to a cached bare mirror, then writes the exact signed ref set atomically.
5. For `connect git-upload-pack`, it bridges Git to `git upload-pack <verified-local-mirror>`.
6. Git performs its normal negotiation against the local mirror. No custom pack protocol crosses the torrent swarm.

This duplicates some objects between the cache mirror and the user's repository but keeps Git semantics robust. A later `list`/`fetch` helper can unbundle directly into the user's object database and avoid the mirror.

`git push got::...` must fail with a clear read-only message. An owner edits with ordinary Git and runs `got publish`; a contributor publishes a fork or uses another writable remote.

### 5.5 Discovery and availability

- Trackers are optional peer-discovery hints, never trusted authorities.
- DHT and PEX provide trackerless peer discovery after the initial descriptor/bootstrap.
- BEP-46 resolves the stable repository key to the latest snapshot.
- Optional HTTPS descriptors and webseeds improve bootstrap and availability without receiving trust.
- Direct `.torrent`/descriptor import and direct peer addresses support disconnected or private-network use.

“Fully P2P” must not imply guaranteed availability. At least one online peer must hold each required artifact, and at least one reachable path must exist for discovery. DHT bootstrap, NAT traversal, churn, and sparse delta swarms need explicit testing. Keep old checkpoint artifacts seeded long enough for new clones.

## 6. Forks and pull-request extension

### 6.1 Forks

`got fork <upstream>`:

1. clones the upstream repository;
2. creates a new repository key and therefore a new repository ID;
3. records the upstream ID locally and in the fork's signed descriptor;
4. preserves all Git object IDs;
5. publishes the fork independently.

The upstream relationship is signed provenance, not a globally unique fork graph. Users can add both repositories as ordinary Git remotes.

### 6.2 Pull requests

A proposal is a signed envelope, not a special Git object required by canonical Git. Minimum fields:

```text
format, proposal_id, sequence, author_public_key,
target_repository, target_ref, base_oid,
source_repository, source_ref, source_oid, source_snapshot,
title, body, creation_time, signature
```

`source_oid` and `base_oid` are authoritative; moving branch names are informational. A proposal update uses the same ID and a higher author-signed sequence.

Workflow:

1. `got pr create --upstream <id>` publishes/records the exact source commit and creates a signed proposal.
2. `got pr export` writes a portable `.gotpr` file; `got pr import` accepts it.
3. The target maintainer verifies the author, fetches the source commit through `got`, reviews with ordinary Git, and merges.
4. The target publisher includes proposal/status artifacts in later signed snapshots so peers replicate PR details with the repository.
5. CI, review comments, approvals, and labels are versioned extension records, not torrent tracker features.

A tracker cannot accept a PR. BEP-44 also does not provide a multi-writer, enumerable target inbox. Initial MVP submission therefore uses portable files and an optional HTTP/email inbox. Fully P2P replication works after target inclusion.

A later BEP-10 extension may gossip signed proposals on repository rendezvous swarms. That protocol needs persistence, spam control, expiry, replay handling, and offline delivery semantics. It is a separate milestone and can offer only best-effort delivery unless durable peers volunteer to store proposals.

Relevant prior art:

- [GitTorrent](https://github.com/cjb/GitTorrent) used a Git transport helper, DHT mutable profiles, and torrent exchange.
- [Radicle](https://radicle.xyz/guides/protocol) demonstrates signed identities, gossip, repository replication, and collaborative objects.
- [git-bug](https://github.com/git-bug/git-bug) demonstrates offline-first collaborative metadata stored with Git. Its model is useful research; its GPLv3 code is not a drop-in dependency for a permissively licensed `got`.

## 7. Security and compatibility review

| Severity | Finding | Required decision |
|---|---|---|
| **Critical** | A raw `.git` directory can expose config credentials, hooks, reflogs, local refs, alternates, and unreachable objects. | Export selected refs only. Never archive the live directory. Test secret exclusion. |
| **Critical** | Torrent piece integrity does not prove that a snapshot came from the repository owner. | Sign snapshots and bind them to artifact SHA-256 values, refs, and sequence numbers. |
| **High** | Mutable refs cannot share one stable torrent info-hash. | Immutable artifacts plus signed BEP-46 snapshot pointers. |
| **High** | A stale DHT response or malicious peer can attempt rollback. | Cache highest valid sequence; reject equal-sequence conflicts and older snapshots. |
| **High** | A publisher can advertise data before any peer has it. | Seed first, update pointer last, retain old snapshots, and test interrupted publication. |
| **High** | Torrent paths and Git object databases are attacker-controlled input. | Enforce path/file/count/size limits, reject links, contain writes, use canonical Git verification, and never import remote hooks/config. |
| **High** | Public torrents have no repository access control and expose peer IP addresses. | MVP is public-only. Document network privacy. Encryption is a separate incompatible-with-normal-Git-payload design. |
| **Medium** | Default snapshot storage duplicates unchanged packs. | Independent immutable bundle torrents and prerequisite-based selection. |
| **Medium** | DHT records expire and swarms lose seeders. | Hourly pointer republication, persistent caches, retention policy, webseed fallback, and clear no-seeder errors. |
| **Medium** | One repository key means one publication authority, not decentralized multi-writer governance. | Single publisher per repository ID in MVP; forks for independent writers. Delegation/key rotation require a later version. |
| **Medium** | PR submission is not automatically decentralized or durable. | Portable signed proposals first; optional inbox; gossip as a separate protocol milestone. |
| **Medium** | `got` already names the Game of Trees VCS command. | Retain the requested product name, but check package/PATH conflicts before release. `git-remote-got` remains the unique helper name. See [Game of Trees](https://gameoftrees.org/). |
| **Low** | Shallow/partial clones, alternates, LFS, and submodules have semantics beyond a normal full bundle. | Full SHA-1 repositories first. Reject unsupported inputs explicitly; do not silently produce incomplete exports. |

Additional requirements:

- Limit metainfo size, artifact count, path depth, ref count, proposal size, and concurrent torrents before allocation.
- Use `git check-ref-format` and allowlisted ref namespaces.
- Do not execute publisher hooks during unattended export.
- Do not invoke a shell for Git commands.
- Keep private keys outside exported data, with restrictive permissions and optional OS keyring support.
- Treat timestamps and human aliases as untrusted display data.
- SHA-256 repositories must use an appropriate bundle version and explicit `objectFormat`; only SHA-1 was tested here.
- Git LFS objects and submodule contents are separate artifacts/remotes. A Git bundle contains pointers and submodule commit IDs, not those external contents.

## 8. Recommended product scope

### Vertical-slice MVP

1. `got install` installs `got` and `git-remote-got` without overriding an existing Game of Trees binary.
2. `got serve --repo .` creates or reuses a repository key, publishes a full bundle and signed snapshot, prints the repository ID/descriptor, and seeds.
3. `got clone got::<id> [dir]` produces an ordinary Git worktree.
4. `git fetch`, `git pull`, and `git ls-remote` work through the helper.
5. `got publish` creates a new immutable snapshot and signed BEP-46 pointer.
6. Full-bundle updates are acceptable only for this first vertical slice; document their bandwidth cost.
7. Explicit direct-peer/descriptor import supports deterministic tests before public DHT tests.

### First usable release

- base/delta bundle selection and periodic checkpoints;
- hourly DHT republication and offline descriptor cache;
- resumable daemon with persistent artifact cache;
- fork creation;
- signed PR export/import/show/fetch and target-side status replication;
- safe handling of interrupted downloads and publication;
- third-party client and public-network interoperability tests;
- clear unsupported errors for push, private repositories, shallow/partial repositories, and LFS-backed expectations.

### Later

- bare-export payload and static webseed/dumb-HTTP gateway;
- hybrid/v2 torrents after creator and interoperability validation;
- direct `list`/`fetch` helper without a cache mirror;
- delegated maintainers and key rotation;
- proposal gossip, comments/reviews, and durable volunteer inboxes;
- optional pure-Go Git paths where canonical compatibility tests justify them.

## 9. Release acceptance tests

A feature is not complete until the corresponding real test passes:

1. **Ordinary client:** download a bundle with at least two non-`got` torrent clients and clone/fetch it with canonical Git.
2. **Ordinary Git:** clone, fetch, pull, annotated-tag fetch, branch deletion, and force-push update through `git-remote-got`.
3. **Trackerless:** discover peers using DHT with trackers disabled; repeat across two real networks and a NATed host.
4. **Replication:** stop the publisher and fetch from two downloader-only peers.
5. **Updates:** resolve two consecutive BEP-46 snapshots; reject forged, altered, equal-sequence-conflicting, and replayed records.
6. **Availability:** publish while the old publisher is interrupted; never expose a pointer to unavailable metadata.
7. **Delta correctness:** fresh clone, delta catch-up, missing-prerequisite backfill, checkpoint compaction, and ref deletion.
8. **Safety:** prove config secrets, hooks, reflogs, local refs, alternates, and unreachable objects are absent.
9. **Hostile input:** path traversal, symlinks, oversized metainfo, corrupt packs, invalid refs, malformed proposals, disk exhaustion, and cancellation.
10. **PR extension:** two users exchange a proposal, retrieve its exact source commit, review it, merge it, and replicate its final status.
11. **Scale:** benchmark a repository with realistic pack size and history; record memory, disk amplification, publish time, clone time, and incremental-fetch bytes.

## 10. Final assessment

`got` is technically viable because all hard primitives already exist: Git bundles and remote helpers, standard torrent files and swarms, and signed mutable DHT records. The PoC demonstrated the main Git and torrent integration paths rather than relying only on library claims.

The successful product is a **signed, immutable snapshot distribution system for Git**, not a mutable `.git` folder shared through one torrent. Keep the first release public and read-only, use canonical Git, publish base/delta bundles as ordinary torrents, and treat PR submission and durable availability as explicit protocols rather than assumed BitTorrent features.
