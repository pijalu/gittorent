---
name: got
description: >
  Operate `got` (Git Over Torrent): initialise and commit without Git, publish and seed signed
  snapshots, clone and update them, reconcile divergence, run the daemon, and diagnose transfers.
  Covers every command, locator, discovery and tracker control, remote administration, cache,
  resource limit, verification step, and common failure.
when_to_use: >
  Use when distributing, mirroring, archiving, or transferring a Git repository without a hosting
  server; when a machine needs local Git operations without a `git` executable; or when inspecting
  or debugging a `gotp1:`, `magnet:`, pointer, torrent, or `got1` publication.
---

# got agent operating manual

`got` publishes verified Git snapshots over BitTorrent. `git-remote-got` is the helper used by
`got clone`, `got push`, and plain Git with `got::` URLs. ML-DSA-87 authenticates repositories and
snapshots; Ed25519 is used only to sign BEP-44 discovery records. There is no legacy repository
authentication mode and no anonymous write path.

Treat publications as **public**: torrents expose peer addresses and provide no access control.
Never send `.git/got/keys/`, an ML-DSA-87 private key, or daemon credentials. Back up the publisher's
key privately; losing it means a new repository identity.

Start with `got version`, `got help`, and `got help COMMAND`. Both executables must be installed;
`got clone` looks for `git-remote-got` next to `got` and then on `PATH`. Keep `GOT_CACHE` and, for
isolated tests, `GOT_DAEMON_STATE_DIR` explicit.

## Publisher quickstart

Run ordinary commands with the checkout as the process working directory. Do not add `--repo` or
`--user` unless the user explicitly needs an outside-checkout or identity override. Starting a new
public project needs no canonical Git executable:

```sh
mkdir demo
cd demo
got init
printf '# My public project\n' > README.md
got add README.md
got commit -m "first commit"
got publish
```

Resolve commit identity independently per key from an explicit author, `GIT_AUTHOR_NAME` /
`GIT_AUTHOR_EMAIL`, repository-local config, then global Git config. `got init --user` writes an
optional repository-local override; it is not routine setup. Never invent an identity or output.

For an existing Git checkout, `got init` is additive and idempotent. Preserve its history, refs,
remotes, config, and worktree; continue using familiar Git commands before publication:

```sh
cd existing-checkout
got init
printf '\nPublic release notes.\n' >> README.md
git add .
git commit -m "prepare public release"
got publish
```

Wait for `serving; press ctrl-c to stop`. Copy the complete **`share gotp1:…`** line to the consumer;
the consumer uses only the untruncated `gotp1:` token as the locator. The token pins this exact
publication and carries the current peer hints. A clone records a `follow:` origin so later pulls can
find newer publications. The default pointer is `.git/got/pointer.json`; do not send it as an
off-machine address because it contains local paths.

Use a second terminal to inspect the publisher:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got daemon repo list
got daemon repo show got1…
got cache info
got resolve --packed 'gotp1:…'
```

A running daemon with at least one repository and torrent is the basic health check. `peers 0` is
normal when idle; uploaded bytes increase after a peer actually receives verified content. `no jobs`
means no background work is pending, not that seeding stopped. Ctrl-C on `got publish` hands seeding
to the automatically started per-user daemon. With daemon use disabled, stopping the foreground
process stops that source of bytes. Run `got serve` from the publisher checkout to re-seed recorded
publications without creating a sequence; share its fresh locator if addresses changed.

For authenticated push, use the focused [publisher push guide](../../docs/quickstart/push.md). It
requires Git 2.40+ on the client and daemon host, a running publisher daemon, and the signing key in
its registered source. From the second publisher checkout:

```sh
got push origin main
```

The daemon checks the update, publishes the next signed sequence, rewrites the pointer, and seeds it.
A consumer without the publisher's key receives a read-only refusal. Running `got init` there creates
a separate fork identity, never write permission.

## Consumer quickstart

Omit the destination to use the validated `got1` repository ID, as with Git's inferred clone
directory. Quote the locator exactly as received and enter the full directory printed by clone:

```sh
got clone 'gotp1:…'
cd got1…
got remote
got pull
```

Append an explicit destination only when the user chooses one. The initial checkout is the pinned,
verified publication. Later `got pull` operations follow the newest publication and fall back to the
pin when discovery cannot answer. `Already up to date.` is a successful no-op. Inspect a publication
without changing the checkout with `got resolve --packed 'gotp1:…'`; `cached true` means a verified
local copy answered, not that a remote seeder is online.

After local commits, a pull can report that the branch and snapshot diverged. The pull records the
new snapshot tip at `refs/remotes/origin/<branch>` without discarding local work. Choose one remedy:

```sh
got rebase                 # replay local commits onto the recorded origin tip
# Or, instead of rebase:
got pull --merge           # retain both histories with a merge commit
got log --oneline -3
```

Rebase preserves authors and messages but creates new local commit IDs. File-level conflicts are
refused; resolve them with canonical Git when available. Neither remedy grants publish permission for
the upstream identity.

Monitor the consumer and explicitly seed its verified cache in a foreground terminal:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
got seed
```

`got seed` serves everything in the selected cache, not only one repository. Use a dedicated
`GOT_CACHE` when that scope is undesirable. Ctrl-C hands the cache seed to the consumer daemon.
Preview retention with `got cache prune --keep 2 --dry-run` before pruning anything.

Use the focused guides for [new repositories](../../docs/quickstart/new-repository.md),
[existing Git checkouts](../../docs/quickstart/existing-git.md), and
[consumers](../../docs/quickstart/consumer.md). The
[real terminal recording](../../docs/quickstart-transcript.md) is the provenance source for captured
output; the [troubleshooting guide](../../docs/troubleshooting.md) collects ordinary remedies. Never
invent output when reporting a run.


## Diagnostic verbosity

Default output is errors/warnings plus normal command results. Select cumulative diagnostics with
`got -v COMMAND` (info), `got -vv COMMAND` (debug), or `got -vvv COMMAND` (trace). `--verbose` repeats
like `-v`; mixed repetitions add up. Prefer global flags before the command, especially for push:
`got -vv push origin main`; after `push`, `-v` belongs to canonical Git.

Info covers daemon connections/starts and fetch activity. Debug adds endpoints, daemon PIDs/readiness,
startup-log path, and verified snapshot metadata. Trace adds fine-grained source/RPC detail and library
debug output. Detached daemon children and `git-remote-got` inherit the selected level (`GOT_VERBOSE`
carries 0–3 to helpers). `GOT_DEBUG=1` remains the compatibility library-debug switch without explicit
flags. Diagnostics use stderr. Never log or expose `GOT_DAEMON_PASSWORD`, Basic credentials,
authorization headers, CA/private-key contents, or repository private keys.

## Locators and trust

Give exactly one locator to `got clone`, `got pull`, or `got resolve`:

| Locator | Invocation | Reachability and freshness |
| --- | --- | --- |
| Packed publication | `got clone 'gotp1:…' [DIR]`; `got resolve --packed 'gotp1:…'` | Pins repository, sequence, snapshot, and optional peers. Share the current complete token. Omit DIR to infer the `got1` ID. |
| Magnet | `got clone 'magnet:?xt=urn:btih:…&x.pe=HOST:PORT' [DIR]`; `got resolve --magnet 'magnet:…'` | Pins the snapshot torrent. Without `x.pe`, DHT discovery must find a peer. |
| Pointer | `got clone --pointer P.json [DIR]`; `got resolve --pointer P.json` | Local/shared-file convenience; names machine-local paths. An existing positional file is always treated as a file. |
| Torrent metainfo | `got clone --torrent REPO.torrent [DIR]`; `got resolve --torrent REPO.torrent` | File transport for the pinned publication; clone records its magnet origin. |
| Repository identity | `got clone --id got1… [DIR]`; `got clone got1… [DIR]` | Follows the newest BEP-44 publication; requires DHT discovery. `--id` also verifies an expected identity with another locator. |
| Follow origin | `got pull` on an origin recorded as `got::follow:…`; `got pull --follow --packed 'gotp1:…'` | Resolve newest first, then use the pin as a fallback. A failed fallback is still an error. |
| Push remote | `git remote set-url origin 'got::/absolute/path/pointer.json'`; `(cd DIR && got push origin main)` | Writable only through the publisher daemon holding the key. A `follow:` origin is not a push target. |

All content still passes signature and repository checks, sequence monotonicity, chunk info-hash plus
SHA-256/size checks, Git pack/index validation, `git fsck --strict`, and an exact signed-ref comparison.
A locator is untrusted routing input, not a reason to skip verification. Never delete cache state to
bypass a rollback refusal.

## Command map

### Publication, transfer, and inspection

| Goal | Command and important controls |
| --- | --- |
| Create a repository/key pair | `got init [--repo PATH] [--branch main] [--bare] [--user "Name <email>"]`; additive on an existing repository and reuses its key. |
| Publish and seed | `got publish [--repo PATH] [--pointer P.json] [--listen ADDR] [--torrent OUT.torrent]`; every run mints the next sequence, then serves in the foreground. |
| Re-seed recorded publications | `got serve [--repo PATH] [--pointer P.json] [--listen ADDR]`; does not pack or increment the sequence. |
| Seed a whole cache | `got seed [--cache DIR] [--listen ADDR]`; no checkout required. |
| Clone/update a target | `got clone LOCATOR [DIR]`; omit DIR for the validated `got1` destination. Rerunning on an existing clone fetches the next snapshot. |
| Pull without Git | `got pull [--repo PATH] [--follow] [--merge] [--timeout 5m]` plus an optional locator flag. |
| Resolve without checkout changes | `got resolve --pointer P.json`, `--packed gotp1:…`, `--magnet 'magnet:…'`, `--torrent FILE`, or `--id got1…`. |
| Authenticated push | `(cd DIR && got push [repository] [refspec…])`; other arguments pass to canonical `git push`. Default policy denies deletes and non-fast-forward updates. |
| Cache inventory/retention | `got cache info [--cache DIR]`; `got cache prune [--keep 2] [--dry-run] [--cache DIR]`. State, the newest mirror, and the torrent database are retained. |
| Version/help | `got version`; `got help`; `got help publish`; `got COMMAND --help`. |

Publish, serve, and seed accept `--chunk-bytes SIZE`, `--max-upload RATE`, `--max-download RATE`, and
`--max-peers N` where shown by `got help COMMAND`. Sizes/rates accept forms such as `256k` and `2M`.
`--chunk-bytes` defaults to 512 KiB; transfer rates are otherwise unlimited and peer count uses the
torrent library default. These limits do not weaken content verification.

### Local Git operations without a `git` executable

Use `--repo PATH` from outside a checkout, or run inside it. Go's flag parser does not combine short
flags: use `got commit -a -m "message"`, not `-am`.

| Operation | Commands |
| --- | --- |
| Stage and inspect | `got add [--repo PATH] [--] PATH...`; `got add -A .`; `got status`; `got diff [--cached|--staged] [FROM TO]`; `got show [REV]`. With no path, `got add` stages all changes including deletions. |
| Commit and history | `got commit -m MESSAGE [-a] [--amend] [--allow-empty] [--author "Name <email>"]`; `got log [-n N] [--oneline]`. Name and email independently use explicit author, `GIT_AUTHOR_*`, local config, then global Git config; identity is never invented. |
| Branches/worktree | `got branch [NAME]`; `got branch -d NAME`; `got checkout [-b|-c] [-f] NAME`; `got switch [-c] [-f] NAME`. `-f` discards local changes. |
| Tags/remotes | `got tag [-m MESSAGE] NAME`; `got tag -d NAME`; `got remote`; `got remote add NAME URL`; `got remote remove NAME`. |
| Merge/rebase | `got merge REF`; `got rebase [UPSTREAM]`. Merge is whole-file, not line-level. Rebase defaults to the recorded `refs/remotes/origin/<branch>` and linearises replayed merge sides. |

### Daemon lifecycle, repositories, and jobs

Normal init/clone/pull/publish/serve/seed operations automatically start or reuse one per-user daemon.
`--daemon auto|off|local|remote`, `--no-daemon`, `--daemon-endpoint HOST:PORT`, and
`--daemon-state-dir DIR` control that policy on daemon-touching transfer commands. The daemon has no
idle shutdown.

```sh
got daemon start [--foreground]
got daemon status [--json]
got daemon statistics [--json]
got daemon stop

got daemon repo add PATH
got daemon repo list [--json]
got daemon repo show REPOSITORY [--json]
got daemon repo remove REPOSITORY
got daemon repo rescan [REPOSITORY]

got daemon jobs list [--json]
got daemon jobs show JOB_ID [--json]
got daemon jobs cancel JOB_ID
got daemon jobs watch JOB_ID
```

Use `repo add` only for a Git repository with `got` records or a cache source, not an arbitrary
directory. `repo remove` unregisters it; it is not a request to delete the checkout. `rescan` refreshes
recorded publications. Job IDs come from `jobs list` or a submitted background operation. `cancel`
requests cancellation; `watch` follows one job; `show` retrieves its current state. Add `--json` only
where the command help lists it, and parse fields rather than matching human-aligned whitespace.

For remote administration, explicitly configure TLS and Basic authentication on the server:

```sh
got daemon start \
  --remote-listen HOST:PORT \
  --remote-tls-cert server-cert.pem \
  --remote-tls-key server-key.pem \
  --remote-basic-file credentials.json \
  [--remote-source-roots /allowed/root] \
  [--remote-public]
```

`--remote-public` is required confirmation for a wildcard bind (`0.0.0.0` or `[::]`) exposed beyond
loopback. Restrict remotely registrable sources with `--remote-source-roots`; separate multiple roots
with the platform path-list separator (`:` on Unix, `;` on Windows). `start` and `stop` always
administer the local host and refuse a selected remote endpoint. Clients select the endpoint and
credentials with:

```sh
export GOT_DAEMON_ENDPOINT=daemon.example:7073
export GOT_REMOTE_CA=/path/to/ca.pem          # or --remote-ca-file
export GOT_REMOTE_USER=operator               # or --remote-basic-user
export GOT_DAEMON_PASSWORD='use-a-secret-channel'
got daemon status --json
got daemon repo list --json
```

A terminal prompts without echo when a user is configured but no password is supplied. Prefer that
prompt: environment values can be visible to process or service inspection. Never put passwords in
repository files, transcripts, or URLs. Remote fetches still construct and verify a local
mirror; an endpoint does not turn the remote daemon into an unverified file proxy.

## Discovery, trackers, and offline operation

`--peer HOST:PORT[,HOST:PORT…]` adds direct byte-source hints; it does not replace the snapshot
locator or supply a missing BEP-44 repository name. `--bootstrap NODES` selects DHT bootstrap nodes.
`--offline` forbids network discovery and uses only supplied hints/cache. `--no-announce` seeds without
DHT or tracker announcements while leaving publication carriers intact. A peer-less magnet or bare
repository ID cannot work offline unless all necessary routing information is already available.

Trackers are availability hints, never trust inputs. Announces use the refreshed/cached/embedded
`ngosang/trackerslist` default unless overridden on resolve, clone, pull, publish, serve, seed, or
daemon start:

- `--tracker URL[,URL…]` supplies one BEP-12 tier; repeat it for multiple tiers. `GOT_TRACKERS` uses
  newlines between tiers.
- `--tracker-list FILE_OR_URL` reads a local file, `file:` URL, or HTTP(S) list. Invalid explicit input
  fails rather than silently selecting public trackers. `GOT_TRACKER_LIST` is the environment form.
- `--no-tracker` / `GOT_NO_TRACKER=1` disables configured and carrier-provided trackers. Publishing
  also strips old announce URLs from reused metainfo. DHT behavior is unchanged.

Use `--offline --no-tracker --listen 127.0.0.1:0` and explicit isolated cache/state directories for
hermetic loopback tests. Such a locator's loopback peer works only on the same machine. For real
sharing, provide a routable listener and any required firewall/NAT configuration.

## Environment reference

Flags take precedence over their corresponding environment settings. Helper processes receive
configuration through the environment because canonical Git cannot pass CLI flags to them.

| Variable | Meaning / default |
| --- | --- |
| `GOT_CACHE` | Verified mirrors, chunks, torrent DB, and tracker cache; `$XDG_CACHE_HOME/got`, else `~/.cache/got`. |
| `GOT_CHUNK_BYTES` | Target chunk size; 512 KiB. |
| `GOT_MAX_UPLOAD`, `GOT_MAX_DOWNLOAD` | Send/receive byte-rate caps, e.g. `500k`, `2M`; unlimited. |
| `GOT_MAX_PEERS` | Established connections per torrent; library default. |
| `GOT_DHT` | `on`/`off` name and peer discovery; `on`. |
| `GOT_DHT_BOOTSTRAP` | Comma-separated DHT bootstrap nodes; public routers. |
| `GOT_DHT_LISTEN` | DHT UDP bind address; empty/all interfaces. |
| `GOT_PEERS` | Comma-separated direct peer hints merged with discovered peers; none. |
| `GOT_NO_TRACKER` | `1` disables all configured and carried trackers; unset. |
| `GOT_TRACKERS`, `GOT_TRACKER_LIST` | Explicit announce tiers or a tracker-list file/URL; refreshed public default. |
| `GOT_DAEMON` | Daemon policy `auto`, `off`, `local`, or `remote`; `auto`. |
| `GOT_NO_DAEMON` | `1` bypasses starting/contacting a daemon; push then refuses. Explicit local daemon policy can override inherited bypass settings. |
| `GOT_DAEMON_STATE_DIR` | Isolates daemon registry, socket, logs, and profile; `$XDG_STATE_HOME/got`, else `~/.local/state/got`. |
| `GOT_DAEMON_ENDPOINT` | Remote daemon `host:port` for administration/push; none. Direct helper fetches refuse it. |
| `GOT_REMOTE_LISTEN` | Environment source for the opt-in remote-control bind; unset/local IPC only. TLS/auth flags remain mandatory. |
| `GOT_REMOTE_CA` | CA PEM used to authenticate a remote daemon; system roots. |
| `GOT_REMOTE_USER` | Remote Basic-auth user; none. |
| `GOT_DAEMON_PASSWORD` | Remote Basic-auth password; otherwise an echo-free terminal prompt when applicable. |
| `GOT_FETCH_TIMEOUT` | Go duration such as `90s`, `10m`, or `1h30m` (plain seconds accepted); bounds helper fetch and a pull without `--timeout`. Helper default is 10 minutes. |
| `GOT_VERBOSE` | Helper/process verbosity 0–3; normally inherited from `-v` flags rather than set manually. |
| `GOT_DEBUG` | `1` restores torrent-library debug logging without explicit verbosity; unset. |

## Reading output and proving a result

`got publish`/`got serve` print `share`, `repository`, `sequence`, chunk counts, `infohash`, `magnet`,
`pointer`, and `seeders`. The `share` line is what a new consumer needs. `repository` is the `got1`
identity; `sequence` must increase; `seeders` must be dialable by the intended consumer. `got serve`
can also print `publications` when old pinned sequences are available again.

`got resolve` reports repository, sequence, digest, head, refs, artifacts, and `cached`. A nonzero exit
or missing expected head is not success. For a cloned result, also check:

```sh
git -C DIR fsck --strict --no-dangling --no-progress
git -C DIR rev-parse HEAD
got daemon status
got daemon statistics
got cache info
```

State which locator and sequence were tested and whether an independent seeder was running. A cached
clone alone does not demonstrate remote reachability. Reproduce documentation workflows from a source
checkout with:

```sh
make build
make check
make e2e
work=$(mktemp -d)
sh scripts/documentation-quickstart.sh "$work" "$PWD/bin"
make site
```

The script's successful final line is `quickstart workflow: PASS`. `make site` must render and validate
every canonical document locally. Do not claim a gate passed unless it was actually run.

For checkout work, `make tools` installs the pinned lint/protobuf tools, `make test` runs unit tests,
`make cross` compiles all six release targets and vets Windows, and `make check` is the complete
pre-commit gate. Optional real-environment checks are `make e2e-network` (LAN/container),
`make e2e-nat` (privileged Docker network namespaces), and `make e2e-interop` (aria2c); read their
prerequisites before running them. Releases are annotated `vX.Y.Z` tags on `main`, not a
`make release` command: only tag and push after the required gates pass, then let
`.github/workflows/release.yml`
re-run its gates, stamp binaries, package archives, and publish checksums.

## Failure modes and remedies

| Symptom | Meaning / action |
| --- | --- |
| `flag provided but not defined: -am` | Use separate Go flags: `got commit -a -m "message"`. |
| `git-remote-got` not found | Install both executables; put the helper beside `got` or on `PATH`. |
| DHT item/name not found | A bare `got1` identity or peer-less magnet needs discovery. Enable `GOT_DHT=on`, configure `GOT_DHT_BOOTSTRAP`, or use a pointer/packed link/magnet with a live peer. `--peer` alone cannot name a repository. |
| DHT announcement warning after publish | The signed snapshot is staged and seeded; only name discovery failed. Use the printed share/magnet/pointer, fix bootstrap reachability, or use `--offline` intentionally for a hint-only test. |
| No peers / artifact transfer timeout | Nobody reachable served the bytes. Publisher recovery is `got serve`; cache recovery is `got seed`. Add a current `--peer` or ask for a fresh share line. Raise `GOT_FETCH_TIMEOUT` only for a legitimate slow transfer. |
| No peers and no discovery source | The locator had no usable peer hint and discovery was disabled. Drop `--offline`, add `--peer`, or use a locator with swarm hints. |
| `invalid packed link` | The `gotp1:` token was truncated/edited. Ask for the entire share line again; never substitute an ellipsis. |
| Wildcard peer `0.0.0.0` is not dialable | The publisher advertised a bind address, not a routable host. It must publish with a reachable listener/address. |
| Snapshot is for a different repository | The supplied `--id got1…` expectation does not match the signed repository; do not bypass it. |
| Rollback/sequence refusal | Cache state already verified a newer sequence. Preserve state and investigate the stale publication; never delete `state.json` as a fix. |
| Divergent pull | Choose `got rebase` or `got pull --merge`; the fetched tip is recorded under `refs/remotes/origin/`. |
| Key requires mode `0600` | On Unix, restrict `.git/got/keys/repository.mldsa87.pem` with `chmod 600`; never weaken key handling. |
| Push needs a running/registered daemon | Run `got daemon start`, inspect `got daemon repo list`, and use the daemon host holding the signing key. `GOT_NO_DAEMON=1` intentionally disables this path. |
| Remote is read-only | Expected for a stranger or a daemon without the writable registration/key. Publish a separate fork identity instead of bypassing authentication. |
| Push needs the repository's own pointer | Set `origin` to `got::/absolute/path/pointer.json`; a `follow:` origin is for reading. |
| Receive-pack requires canonical Git | Install Git 2.40+ on both push client and publisher daemon host. Other local operations can remain Git-free. |
| Daemon repo add rejects a path | Register only a repository with `got` records or a cache source. Check existing registrations with `got daemon repo list`. |
| Windows cannot access `.torrent.db` | Another `got` process still holds the cache. Let it exit; do not delete the database. |

## Deeper documentation

- [Concepts and verification](../../docs/concepts.md)
- [Publisher and seeding guide](../../docs/seeding.md)
- [Plain Git and push guide](../../docs/git.md)
- [Platform support](../../docs/platforms.md)
- [Production readiness](../../docs/production-readiness.md)
- [Daemon design](../../docs/plan/daemon.md)
- [Normative protocol decisions](../../docs/plan.md)

Planning and research pages can record historical design decisions. Follow the current binary help and
protocol-v1 rules above, never a superseded authentication or locator design.
