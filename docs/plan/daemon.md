# Daemon and persistent seeding plan

Status: implemented requirements — M20–M26 are shipped; §12 names the
acceptance evidence for the push path and states what ran and what did not.
This document extends
[`../plan.md`](../plan.md). It does not change the current read-only wire
protocol or authorize an implementation to relax any existing publication
verification.

The daemon's reason to exist is **seeding**. It keeps verified torrents,
DHT/BEP 51 announcements, and publisher resumptions available after individual
`got` commands exit. Downloads are work needed to obtain content that the
daemon can verify and seed; the daemon is not a general remote shell, Git
worktree manager, repository authority, or replacement for the swarm.

The key words **MUST**, **MUST NOT**, **SHOULD**, and **MAY** have their usual
RFC 2119 meanings.

## 1. Decisions and non-goals

### 1.1 One daemon, many repositories

- There is one default daemon per user and got profile, not one daemon or
  BitTorrent listen socket per repository.
- A daemon serves every repository in its persistent registry: repositories
  populated by `init`, `clone`, `pull`, or `publish`, repositories explicitly
  registered by path, and eligible artifacts already in the cache roots under
  its control.
- It MUST NOT scan arbitrary disks, home directories, or Git directories to
  discover content. Registry and cache enumeration are bounded to locations
  explicitly owned or registered by got.
- Local publisher content is seeded directly from its existing
  `<git-dir>/got/data` directory. It MUST NOT be copied into a second daemon
  cache merely to make it seedable.
- Pulled snapshots, chunks, and metainfo continue to seed from the existing
  verified cache. A remote daemon's cache is persistent storage on the remote
  host, not a path on the client.
- An ordinary Git repository with no got publication is not signed or
  published merely because it is registered. An ordinary clone with no local
  got cache has nothing new to seed until a fetch or publication supplies
  verified artifacts.

### 1.2 Local and remote roles

**Local daemon** is the default. An eligible local operation auto-starts it by
re-executing the same `got` binary in a detached child process. The daemon
survives its launching command and has no idle timeout.

**Remote daemon** is an explicitly operated process on another host. The
operator starts it there with the normal `got daemon start` CLI (directly or
under an OS service manager if desired). A remote client MUST NOT fork a
process on the remote host, invent an SSH bootstrap, or silently start a local
substitute. A stopped remote daemon is unavailable and the client reports that
fact; Basic authentication cannot start a process that is not listening.

A remote control connection manages state on the daemon host. Remote clone or
pull materializes a verified mirror and cache on that host and leaves the
repository seeding there. It does not modify a checkout on the client. Local
checkout/worktree application remains in the local CLI after a local fetch.
This distinction MUST be visible in command output and API results.

### 1.3 What remains decentralized

The daemon is an ordinary long-lived peer and an optional control endpoint.
It is not a tracker, repository root, global account service, mandatory relay,
central metadata index, or privileged network node. Clients retain support for
the existing direct in-process path with `--no-daemon`. BitTorrent payload,
metainfo, DHT records, and signatures retain their existing formats.

The default swarm remains public and read-only. The separately gated publisher
extension in section 12 does not make anonymous BitTorrent peers writable and
does not replace signed-snapshot verification.

## 2. Configuration and process state

Configuration precedence is explicit flag, environment variable, got config,
then default. Helper-launched operations use environment/config because a Git
remote helper has no ordinary CLI argument channel. A safe configuration must
not silently change merely because a daemon was already running.

State is rooted at a platform-appropriate per-user got state directory,
overridable for tests and isolated profiles. It contains at least:

```text
<state-root>/
  daemon.json                 # non-secret configuration and format version
  registry.json               # repositories and their durable source records
  daemon.sock or named pipe   # local default, platform-specific
  daemon.pid                  # diagnostic; never the sole liveness check
  daemon.jsonl                # bounded structured operational log
  remote/
    cache/                    # server-local persistent download/seed cache
    tls/                      # private server key and certificate, if file-backed
```

The implementation MAY use a small transactional database instead of JSON, but
MUST define schema versions, atomic update/recovery behavior, file ownership,
and upgrade rollback. Registry and configuration writes are serialized and
crash-safe. Secrets, Basic credentials, private signing keys, and TLS private
keys MUST NOT appear in logs, status output, protobuf messages, or command
arguments.

Relevant settings are:

| Setting | Default | Meaning |
|---|---|---|
| `--daemon` / `GOT_DAEMON` | `auto` | `auto`, `off`, or explicit `local`/`remote` policy |
| `--no-daemon` / `GOT_NO_DAEMON=1` | false | bypass both auto-start and daemon use |
| `--daemon-endpoint` / `GOT_DAEMON_ENDPOINT` | local IPC | explicit remote `host:port` selects remote mode |
| `--daemon-state-dir` / `GOT_DAEMON_STATE_DIR` | per-user state | isolated registry, cache, IPC, and logs |
| `--remote-listen ADDR` | disabled | opt-in TCP listener on the daemon host |
| `--remote-tls-cert`, `--remote-tls-key` | required for remote | server authentication material |
| `--remote-basic-file` | required for remote | operator-provisioned Basic credentials |
| `--remote-basic-user`, `GOT_DAEMON_PASSWORD` | unset | client credential input; never a password flag |
| `--daemon-download-concurrency` | bounded small value | simultaneous repository jobs |
| `--daemon-seed-limit` | bounded/configurable | maximum simultaneously loaded torrents |

The exact names may be implemented with the repository's config conventions,
but `GOT_DAEMON_ENDPOINT` and `GOT_NO_DAEMON` are compatibility surfaces for
`git-remote-got`. Remote credentials SHOULD come from an interactive prompt,
file descriptor, or an OS secret store where available. Environment passwords
are supported for automation but documented as visible to some process and
service inspection mechanisms.

The daemon executable is `got daemon start --foreground`; foreground mode is
also the unit used by launchd, systemd, and Windows service wrappers. The
normal `got daemon start` command performs local detachment unless
`--foreground` is supplied. Remote operators run the same command on the
remote machine; remote network reachability alone never authorizes process
creation. `start` always administers the host on which it executes and is not
an RPC. An ambiguous combination of a client remote endpoint and local start
configuration is an error rather than a reason to launch an unintended local
daemon.

## 3. Registry and durable seed sources

A registry record contains a stable repository ID, canonical repository URI,
local source path where applicable, publisher metadata, verification/cache
identity, enabled state, and last observed error. A remote record additionally
identifies a server-local mirror/cache path. Paths are not globally unique
repository identities and are never returned as client-local paths by a remote
API.

Registration operations are:

```text
got daemon repo add PATH [--repository URI]
got daemon repo list [--json]
got daemon repo remove REPOSITORY
got daemon repo rescan [REPOSITORY]
got daemon repo show REPOSITORY [--json]
```

`add` validates that the path is a supported got repository/cache source,
records it without publishing unsigned content, and schedules verified torrent
recovery. `remove` unregisters and stops serving its torrents but MUST NOT
delete a Git repository, publisher state, or cached objects. `rescan` examines
only that record's known got directories/cache roots, verifies candidates, and
updates the registry. Missing or temporarily unavailable paths are marked
degraded, not silently forgotten. Reparse points/symlinks, path replacement,
cross-device moves, and permission errors MUST NOT cause publication of an
unrelated directory.

Successful `got init`, `clone`, `pull`, and `publish` register their repository
automatically when daemon mode is enabled. `init` performs registration only:
it neither signs nor publishes an ordinary Git repository and has no torrent to
load yet. Registration is durable even if a subsequent seed operation is
waiting for data. With `--no-daemon`, the command does not contact the daemon;
it MAY update only the ordinary cache/publisher state. A later explicit `repo
add`/`rescan`, or an owned-cache scan for artifacts already in that cache,
makes eligible content available. The CLI MUST NOT claim that a repository is
currently seeding when registration or daemon startup failed.

On startup and after explicit rescan, the daemon:

1. acquires the appropriate cache/source locks and validates state format;
2. enumerates only registered got data directories and owned cache roots;
3. verifies the complete snapshot, chunk hashes/sizes, info-hashes, signatures,
   sequences, and storage bindings needed by the existing publication rules;
4. loads publisher staging state without committing incomplete staging;
5. resumes eligible verified torrents and their announcements; and
6. records unavailable or invalid sources without deleting the sole recovery
   copy or changing the last-good repository snapshot.

Recovery is idempotent. Restarting MUST NOT republish a new snapshot, rotate a
key, mint a new info-hash for unchanged content, or reset cumulative
statistics. Invalid candidates are quarantined/rejected, never seeded merely
because their filenames look complete.

## 4. Shared transfer engine and ownership

The current per-command ownership boundaries MUST be refactored before the
persistent daemon is wired into fetch paths:

- `fetch.Fetch` currently constructs transfer resources and
  `fetch.Result.Close` stops `Result.Serving`.
- magnet and DHT resolution currently open their own torrent peers/announce
  sets.
- publisher `Publish`/`Resume` returns a seeder whose lifetime belongs to the
  foreground command.
- cache seeding and publisher seeding currently use different data roots.

Introduce an internal `transfer.Engine` (name illustrative) with explicit
ownership, reference counting, idempotent close, dynamic add/remove, and
per-repository job cancellation. The engine owns one configured DHT node,
announce manager, BitTorrent listen configuration, and torrent client where
the storage backend supports multiple roots. A peer MUST NOT be closed when an
individual fetch consumer closes its result while the daemon still owns a
seed.

The preferred implementation is one torrent client with per-torrent storage
bindings for publisher `<git-dir>/got/data`, pulled cache, and remote cache
roots. `anacrolix/torrent.AddTorrentOpts.Storage` is a candidate mechanism, not
an assumed solution. A spike MUST prove concurrent piece completion,
verification, per-root paths, close/reload, and announcement behavior for two
different roots on one client. If the storage contract cannot safely support
this, use a bounded pool of peers sharing the DHT and explicit listen/socket
ownership; do not create an unbounded peer per repository.

The engine separates a short-lived **fetch lease** from a persistent **seed
registration**. A lease exposes verified metadata/data and progress to its
caller; releasing it never implicitly unregisters a durable seed. Explicit
unregister, coordinated prune, daemon shutdown, or a configured retention
policy can release the seed after active users are drained.

The daemon is the sole owner of its listener/announce resources. A local
`--no-daemon` command uses the existing isolated direct engine and therefore
can have different ephemeral network resources; it does not attach to or stop
the daemon. It still obeys the existing offline and upload flags.

## 5. Local startup, readiness, and shutdown

For an eligible local operation in `auto` mode:

1. Resolve the same executable and state/configuration identity.
2. Try the authenticated local health RPC. A compatible healthy daemon is
   reused; `start` is idempotent.
3. If no listener exists, acquire an atomic single-starter lock. Another
   starter must be awaited rather than spawning a competing daemon.
4. Re-execute the same binary as `got daemon start --foreground` with a
   sanitized explicit environment, detached standard input, bounded startup
   log capture, and platform-specific detached process/session attributes in
   build-tagged files.
5. Poll health until ready, the child exits, or a bounded timeout expires.
   Readiness means configuration/registry recovery and the control listener
   are usable, not that every historical torrent has finished loading.
6. Report the actual daemon PID/version/endpoint and an actionable startup log
   excerpt on failure. Remove only state owned by the failed starter.

The daemon MUST remain active after the launching command completes. There is
no idle shutdown. Explicit `got daemon stop`, service-manager termination, or
process crash are the normal ways it leaves. A second start with incompatible
listen, state, cache, authentication, or build settings fails clearly rather
than silently accepting flags that do not apply to the live process.

Stop performs an authenticated graceful drain: stop accepting new jobs, stop
announcing new work, allow or cancel active jobs according to a bounded grace
period, persist registry/statistics, close torrents/DHT/listeners, and release
locks. A second stop of an absent daemon succeeds. Forced termination is a
separate explicit operation and does not skip crash recovery checks.

Local IPC uses a Unix socket with a user-only parent directory and peer
credential checks where supported. Windows uses an appropriately ACL'd named
pipe and client/server identity validation. If a platform cannot safely
provide the default IPC mechanism, daemon mode fails closed with instructions;
it MUST NOT silently use an unauthenticated TCP port. Abstract sockets,
symlinked state directories, stale sockets, PID reuse, and a malicious process
already bound to the endpoint require explicit tests.

## 6. Remote access and authentication

Remote access is disabled by default. Enabling it requires all of:

- an explicit TCP bind address chosen by the operator;
- TLS with a server certificate and private key;
- a client trust configuration (a pinned CA/certificate or properly provisioned
  DNS certificate); and
- an operator-provisioned Basic credential database and authorization policy.

Use gRPC over TLS 1.3 with HTTP/2. Both client and server MUST restrict key
establishment to X25519MLKEM768 (RFC 10024): neither an empty/default group
list nor a classical-only fallback is permitted. Go 1.27 provides ML-DSA X.509
and TLS support, so every certificate in the verified chain, including its root,
MUST use ML-DSA-87. P-256, P-384, RSA, Ed25519 and every other classical
certificate chain are refused at server startup and after client chain
verification; there is no interim classical-certificate exception. The client
MUST authenticate the server and MUST NOT offer an insecure-skip-verify
production option. Basic authentication follows
RFC 7617 semantics, but Base64 is not encryption: credentials are sent only
inside the authenticated TLS channel. Plaintext remote TCP, wildcard binds
without an explicit warning/confirmation, and credential command-line flags
are prohibited.

A credential record contains a user identity, a salted password hash using a
memory-hard password KDF, enabled/role information, and per-repository write
policy if section 12 is enabled. Verification uses constant-time comparison
of derived authenticators and bounded verification concurrency. Repeated
failures receive generic errors and per-user/source throttling. TLS and RPC
handshakes have deadlines; connections, streams, message sizes, and job queues
have finite limits. Basic credentials authorize daemon operations only. They
are not repository signing identities and never relax client-side ML-DSA-87
signature, info-hash, or sequence checks.

The local client obtains server TLS trust and credentials through explicit
configuration. Passwords are prompted without echo or read from a protected
file/descriptor/secret store. A remote daemon never returns its credential
database, signing key, TLS private key, arbitrary files, or an unrestricted
path-fetch API.

## 7. Control protocol: Protobuf and gRPC

Use a committed, versioned `proto/gotd/v1/daemon.proto`, generated Go bindings,
and `buf lint`/breaking checks (or an equivalent pinned generator pipeline).
Protobuf is a good fit for typed control messages, progress events, errors,
and statistics. It is not a reason to encode multi-megabyte Git packs, entire
mirrors, or torrent payloads in one message. BitTorrent chunks remain on the
BitTorrent protocol; large future Git receive-pack data uses bounded streaming
frames, not a monolithic protobuf blob.

The initial service is deliberately narrower than “run any got command”:

```protobuf
service Daemon {
  rpc Health(HealthRequest) returns (HealthReply);
  rpc Status(StatusRequest) returns (StatusReply);
  rpc Statistics(StatisticsRequest) returns (StatisticsReply);
  rpc Stop(StopRequest) returns (StopReply);

  rpc ListRepositories(ListRepositoriesRequest) returns (ListRepositoriesReply);
  rpc AddRepository(AddRepositoryRequest) returns (RepositoryReply);
  rpc RemoveRepository(RemoveRepositoryRequest) returns (RepositoryReply);
  rpc RescanRepository(RescanRepositoryRequest) returns (JobReply);

  rpc Pull(PullRequest) returns (JobReply);
  rpc Publish(PublishRequest) returns (JobReply);
  rpc GetJob(GetJobRequest) returns (JobReply);
  rpc ListJobs(ListJobsRequest) returns (ListJobsReply);
  rpc CancelJob(CancelJobRequest) returns (JobReply);
  rpc WatchJob(WatchJobRequest) returns (stream JobEvent);
}
```

`Pull` means resolve/fetch/verify/materialize a mirror in a named daemon-local
destination and retain its eligible artifacts for seeding. It does not mean
changing a remote caller's checkout. In daemon mode a local `got pull` uses the
daemon for the transfer, then MUST perform `applyMirror` and worktree updates
locally. A local clone/helper likewise reads the verified mirror in the shared
local cache after the daemon job; mirror and pack bytes do not cross gRPC.
`Publish` stages, verifies, and resumes publication of a registered source;
it is not the receive-pack extension.

An explicitly remote endpoint selects remote-state administration, not a
transparent accelerator for a local checkout. Ordinary `git-remote-got`
fetch/upload-pack requires the shared local verified mirror and therefore
rejects a remote daemon endpoint with a remedy to unset that endpoint and use
the local daemon or `GOT_NO_DAEMON=1`; it never silently downloads directly
instead. The M26 receive-pack stream is the explicit exception because its
byte protocol and security boundary are designed separately.

Requests carry protocol version, idempotency key where mutation is possible,
and a bounded repository identifier. Replies carry stable machine-readable
codes, safe diagnostics, repository ID, and server-local artifact identity.
Events carry job ID, sequence, phase, verified bytes/total bytes when known,
peer counts, rates, and terminal error. Event streams support reconnect by job
ID without replaying unbounded history. Unknown enum values and newer optional
fields are tolerated according to protobuf compatibility rules; incompatible
major versions fail before mutation.

Control deadlines, maximum concurrent streams/jobs, per-request and total
message limits, flow-control limits, cancellation, and authentication are
mandatory at the server and client. Progress does not log pack contents,
credentials, private keys, or arbitrary local paths to remote callers. A
client disconnect cancels only its transient observation stream; durable
seed registrations and explicitly remote jobs continue.

The client library exposes synchronous health/status plus job handles and
progress callbacks. It maps context cancellation, unavailable, unauthenticated,
permission denied, conflict, resource exhausted, and internal errors to stable
CLI categories. Startup failure never silently falls back to direct mode.

## 8. CLI behavior and `--no-daemon`

The control surface is:

```text
got daemon start [--foreground] [--remote-listen ADDR ...]
got daemon stop
got daemon status [--json]
got daemon statistics [--json]       # `stats` MAY be an alias
got daemon repo add|list|remove|rescan|show ...
```

`status` reports configured/live endpoint, PID and version when available,
health, uptime, registry counts, active/queued jobs, listener/DHT state, and
last error. It does not require the daemon to be stopped to read state and
does not expose secrets. `statistics` reports cumulative and interval counters
with units: verified bytes downloaded/uploaded, torrent/repository counts,
active peers, announces, cache usage, job outcomes, and restart recovery
failures. Counters survive restart; live gauges are explicitly marked.

For `init` (registration only), `clone`, `pull`, `resolve`, `publish`, `serve`,
and `seed`, daemon mode is the default when a daemon is useful. Direct Git
plumbing commands such as `config`, `log`, `show`, `branch`, and `commit`
remain local and do not start a daemon. `got publish` retains its
stage/verify/seed/pointer-last ordering, but its daemon-owned seed remains
registered after the command exits. The legacy foreground `serve`/`seed`
behavior remains available explicitly during migration.

`--no-daemon` means **do not start, contact, or depend on a daemon**. It runs
the existing direct in-process implementation with its normal lifetime. It
does not stop an already-running daemon, imply offline/no-upload, unregister
content, or make an unverified mirror usable. It is also available as
`GOT_NO_DAEMON=1` for helper invocations. An explicitly remote endpoint plus
`--no-daemon` is a usage error: the user must unset the remote endpoint to
request a local direct operation. The CLI must not silently retarget remote
state to the local machine.

`git-remote-got` receives `GOT_DAEMON`, `GOT_DAEMON_ENDPOINT`,
`GOT_NO_DAEMON`, and the credential/trust settings through its environment or
repository configuration. It preserves the remote-helper stdin/stdout protocol,
never emits progress garbage on that stream, and does not print secrets in
diagnostics. Fetch/capability behavior remains unchanged until receive-pack is
explicitly implemented.

## 9. Scheduling, statistics, and cache maintenance

A job has `queued`, `resolving`, `downloading`, `verifying`, `materializing`,
`seeding`, `cancelling`, `succeeded`, `failed`, or `cancelled` state as
applicable. Terminal states are immutable and include a stable error code.
Per-repository updates are serialized where they touch staging, refs, signing,
or pointer state; independent repositories can download concurrently within
global and per-repository limits. Duplicate requests with the same idempotency
key return the same job rather than publishing twice.

The scheduler bounds active jobs, queued jobs, concurrent pieces/torrents,
open files, memory used by verification, and remote streams. Backpressure and
resource-exhausted errors are explicit; no unbounded goroutine per repository,
peer, or progress subscriber is allowed. Cancellation releases fetch leases
but does not automatically delete verified cache content or durable seeds.

Prune requires special treatment because the current seed loop holds the cache
shared lock for its entire life while prune takes the exclusive lock. The
daemon MUST mediate prune: pause new affected fetches, quiesce/unregister the
affected torrents and announcements, release the shared lock, run the existing
exclusive prune/rename/quarantine procedure, then rescan verified cache
entries and resume seeds. It MUST NOT upgrade a held shared lock recursively,
delete a file still in use, or leave permanent daemon mode blocking all cache
pruning. A normal daemon-mode prune uses that coordination. A direct
`--no-daemon` prune never contacts the daemon; if its shared seed lock prevents
the exclusive operation, it reports the lock conflict without corrupting state.

Metrics are best-effort observability, never proof of publication. Logs are
bounded and rotated, and a status request cannot be used as an unbounded data
exfiltration or metrics-cardinality endpoint.

## 10. Failure, compatibility, and threat model

- A daemon crash leaves the last committed snapshot and verified cache usable.
  Recovery rejects partial staging and resumes only verified content.
- A registry path disappearing, a changed binary version, or a schema mismatch
  produces a degraded status and safe error, not silent repository deletion or
  trust bypass.
- A running daemon with incompatible major protocol, state, or security config
  is not reused. The user receives an explicit upgrade/restart instruction.
- An unreachable or failed local auto-start fails the daemon-backed operation
  with its underlying cause. It never silently switches to a different trust
  or storage mode.
- A remote caller cannot request arbitrary host paths, shell commands, Git
  config changes, signing-key reads, or unbounded downloads. Repository and
  destination identifiers are validated against registry policy. Remote
  `repo add PATH` is an administrator-only operation restricted to configured
  source roots; ordinary clients identify already registered repositories by
  opaque ID/URI rather than probing server filesystem paths.
- TLS/Basic compromise authorizes only the configured daemon operations. It
  does not make a malicious snapshot valid. A publisher signing key held by a
  receive-pack daemon is a high-value secret; compromise of that daemon
  is equivalent to compromise of that publisher identity until key rotation
  and recovery under the existing snapshot rules.
- Daemon availability is not required for a correctly configured direct
  client or for other swarm peers. No daemon becomes a single source of truth
  for refs, keys, or snapshots.

## 11. Ordered implementation milestones

Each milestone follows the repository's test-first rule: add a failing test
that demonstrates the missing behavior, run it, implement the smallest change,
then run focused, full-race, fuzz, vet, Git, and loopback-network gates. No
milestone claims success based only on a unit mock.

### M20 — Contracts, generated API, and process supervisor

1. Finalize the state/config schema, endpoint syntax, exit/error codes, and
   `gotd/v1` protobuf without payload-bearing RPCs. Add compatibility tests
   for unknown fields, malformed requests, message bounds, and version mismatch.
2. Add pinned proto generation and dependency/license notices; generated files
   are reproducible and checked in if that is the repository convention.
3. Implement the internal daemon supervisor with build-tagged Unix and Windows
   process attributes, single-starter locking, readiness, bounded logs, PID
   reuse/stale endpoint handling, and graceful drain.
4. Add `--foreground`, `start`, `stop`, `status`, and health RPC. Test repeated
   start/stop, child failure, timeout, concurrent starters, CLI exit persistence,
   and no idle timeout, before any fetch traffic routes through it (M21
   switches fetch over; the check keeps the lifecycle honest in isolation).

### M21 — Shared transfer engine and source adapters

1. Write ownership/lifetime tests proving that closing a fetch result does not
   stop a daemon-owned seed and that one engine serves two repositories.
2. Refactor `fetch`, `magnet`, `dhtx`, `publish`, and `seed` to accept explicit
   engine/peer interfaces while preserving direct mode. Keep the normal
   verification order and error semantics unchanged.
3. Run the per-torrent storage spike using `AddTorrentOpts.Storage`; test two
   roots, duplicate info-hashes, reload, piece completion, and close races.
   Select the bounded alternative if the spike fails.
4. Add dynamic registration, per-job cancellation, shared DHT/announce
   ownership, and race-tested shutdown. Run loopback BitTorrent and Git
   acceptance before enabling auto-start.

### M22 — Registry, direct local seeding, and persistent remote cache

1. Implement transactional registry CRUD, automatic registration hooks,
   canonical source identities, missing-path/degraded handling, and `repo`
   commands. Test symlink/path replacement and no arbitrary disk scanning.
2. Recover publisher artifacts directly from `<git-dir>/got/data` and pulled
   artifacts from the existing cache. Test restart after CLI exit, crash,
   duplicate snapshots, partial staging, and changed/missing sources.
3. Implement daemon-local remote cache/mirror materialization and persistent
   metadata. Test client disconnect followed by a fresh peer download from the
   remote daemon, and daemon restart without the original client.
4. Add retention accounting and the coordinated prune/quiesce/rescan protocol.
   Prove that prune eventually obtains its exclusive lock and never removes a
   live torrent's data.

### M23 — Local auto-start and command integration

1. Enable `auto` only for explicitly enumerated transfer/publication commands
   plus registration-only `init`. Route fetch/magnet/publish seed leases
   through the client library while keeping local mirror application in
   `cmd/got/pull.go`.
2. Implement `--no-daemon`, environment/config precedence, remote-endpoint
   validation, and helper propagation. Test direct mode with a running daemon,
   auto-start failure, incompatible live config, and no silent fallback.
3. Preserve foreground `serve`/`seed` compatibility and publish ordering. Add
   end-to-end tests where the original command exits and a new client can
   download/verify every signed ref from the persistent seed.

### M24 — Remote control, security, and observability

1. Add TLS setup/validation, credential-file provisioning, Basic interceptors,
   per-user authorization, throttling, bounded connections/streams/messages,
   and secret-redaction tests. Test bad certificates, wrong passwords, replayed
   idempotency keys, and unauthenticated remote attempts.
2. Implement job submission/watch/cancel, repository status/statistics,
   restart-persistent counters, bounded logs, and actionable CLI rendering.
   Test slow clients, disconnects, queue saturation, and cancellation races.
3. Exercise the real remote topology: operator starts the remote CLI, client
   submits a named repository job, remote cache persists, client disconnects,
   and a separate swarm peer retrieves and verifies the content. Test stopped
   remote startup failure and verify that no remote fork/SSH fallback occurs.

### M25 — Cross-platform and operational acceptance

1. Run Unix socket/peer-credential and Windows named-pipe/ACL suites, service
   wrapper tests, upgrade/schema compatibility tests, and crash-recovery soak
   tests. Include low file-descriptor and disk-full failures.
2. Run full `go test -race ./...`, fuzz suites, `go vet ./...`, focused cache,
   publisher, helper, and loopback Git/BitTorrent tests, then a real-network
   soak with multiple repositories and concurrent clients.
3. Update command/help/security/configuration documentation and licensing for
   actual dependencies. Document remote TLS/credential provisioning, storage
   requirements, prune behavior, key custody, backup/recovery, and the fact
   that the daemon is a seed rather than a repository authority.

### M26 — Optional authenticated receive-pack publisher extension

This was built after M25 as a separate milestone and is shipped. `git push`
against a repository the daemon publishes now goes through the receive-pack
publisher; an unregistered daemon still refuses every push, and `got publish`
remains the publication flow for turning a repository into a pointer.

## 12. Authenticated `got push` / receive-pack design

Shipped as specified in §12.1–§12.4. The acceptance evidence for the push
path is the publisher suite (`internal/daemon/publisher*_test.go`), the
helper unit tests (`internal/helper/receive_internal_test.go`), and the end
to end pushes in `internal/e2e` (local read-only refusal, remote admin
accepted / non-admin refused). What ran for M20–M26: `make check` (vet,
staticcheck, lint, license, unit tests, cross-platform GOOS vet) and the
full loopback e2e suite (`go test -tags e2e ./internal/e2e/`), including
real Git pushes, real torrent transfers, daemon restarts and kill -9 crash
recovery. Not run: `go test -race` end to end and a real-network soak with
multiple hosts — the M25 acceptance items that need more than one machine
(loopback topology and crash-recovery soak stand in for them, and
`TestCrashRecoverySoakAfterSigkill` plus the dhtmulti relay suite cover the
multi-client behavior on one host). Also not run natively: the platform IPC
ACL suites (Unix peer credentials, Windows named-pipe ACLs) and service
wrappers — the daemon socket is permission-checked by path (0700 state
directory) and startup behavior under fd/disk exhaustion is covered by
`TestLowFileDescriptorStartupRecovers` and
`TestServeStartupFailsCleanWhenStateUnwritable`.

### 12.1 Scope and authorization

The extension is an explicitly configured publisher endpoint on a daemon that
holds the repository's signing key and has a writable registered repository.
It is not anonymous swarm write access. The anonymous public read path and all
existing signature/sequence rules remain unchanged.

A client must authenticate over TLS as in section 6 and be authorized both by
daemon user policy and by the individual repository's write policy. Policy
specifies allowed ref namespaces, whether deletes are allowed, whether
non-fast-forward updates are allowed, maximum pack/object sizes, and whether
atomic multi-ref updates are required/supported. Default policy denies deletes,
hidden refs, and non-fast-forward updates. The server MUST NOT infer authority
from possession of a torrent, knowledge of an info-hash, or a valid Basic
password alone.

### 12.2 Protocol and streaming boundary

Implement `got push` and the Git remote-helper `connect git-receive-pack`
capability using a separate versioned RPC, for example
`Publisher.ReceivePack(stream ReceiveFrame) returns (stream ReceiveEvent)`.
It carries pkt-line commands/capability negotiation and bounded pack data
frames, or uses a byte-stream equivalent that exactly preserves the Git
protocol. It does not transcode pack bytes into JSON or send an entire push as
one protobuf message.

The initial implementation MUST negotiate only capabilities actually enforced:
`report-status`, `side-band-64k` or the equivalent progress channel, `atomic`
when all-ref atomicity is implemented, `delete-refs` only when policy allows,
and the object format supported by the repository. Unknown required
capabilities fail before pack acceptance. Every command includes the expected
old OID and proposed new OID; the server re-reads the current ref under the
repository update lock before applying anything.

The server enforces frame/message limits, total pack limits, decompression and
object-count limits, deadlines, idle timeouts, cancellation, and a bounded
number of receive-pack sessions per user/repository. Before the durable commit
point below, client disconnect aborts quarantine and changes no refs or
pointer. After it, disconnect does not roll back an accepted transaction: the
job remains queryable and recovery finishes its exact frozen publication. A
network retry uses the idempotency/session identifier to attach to or retrieve
that result; it must not apply a ref update twice.

### 12.3 Quarantine, validation, and publication

Receive-pack processing follows Git's server-side safety model. M26 initially
requires an atomic transaction for every multi-ref update; it does not expose
a partially applicable ref set:

1. Authenticate and authorize the session and each proposed ref/update before
   reading unbounded data.
2. Write the incoming pack into a temporary per-push quarantine object
   directory/alternate, never directly into the live object database.
3. Index and strictly check the pack, resolve thin packs against a bounded
   authorized object set, run connectivity/reachability checks, verify object
   formats and ref syntax, and enforce repository policy. Quarantine
   environment variables and all object reads must remain scoped to the push.
4. Acquire the per-repository update/publication lock, excluding both other
   pushes and ordinary `got publish`. Compare every expected old OID with the
   current value and reject stale/non-fast-forward updates by default. Persist
   a transaction record containing the session ID, expected/proposed refs, and
   current snapshot sequence/digest.
5. Build a **frozen candidate** from the proposed ref view plus quarantined
   objects without changing live refs or the pointer. Run the normal publisher
   plan/build/strict index/fsck/exact-ref checks, stage all content-addressed
   data, sign the next snapshot, create and verify its metainfo, and start a
   durable daemon seed for those exact artifacts. Record the signed snapshot
   digest and artifact identities as `prepared`. A failure before the commit
   point aborts the push and leaves both live refs and pointer unchanged.
6. While still holding the update lock, re-read every old OID and the current
   publication sequence/digest. Persist `committing`, then use canonical Git's
   atomic ref transaction to migrate the validated quarantined objects and
   commit exactly the frozen ref set. This is the receive-pack commit point.
   No other ref set may be substituted afterward.
7. Confirm the prepared candidate is still completely staged, verified, and
   registered for seeding; write publisher state for that exact snapshot, then
   write the signed pointer/DHT item last and mark the transaction committed.
   Return receive-pack `report-status`/sideband results, the stable job ID,
   and the resulting locator only after this point. Clients still verify the
   signed snapshot and exact refs on later fetches; the daemon's success
   response is not a trust substitute.

The implementation MUST reuse Git's `receive-pack` quarantine and atomic ref
transaction machinery where possible rather than reimplementing reachability
and ref locking. The publisher API therefore needs an explicit prepared
candidate/commit boundary rather than a receive-pack handler calling today's
monolithic `Publish` after refs have already moved.

Crash reconciliation is deterministic:

- Before `committing`, or when every ref still has its expected old value,
  abort the candidate. Unreferenced staged chunks may remain content-addressed
  cache data, but no pointer advances.
- After the atomic ref transaction is observed at exactly the proposed values,
  resume seeding and finish publisher state/pointer for the recorded signed
  candidate. Never replan from newer worktree state, sign a different snapshot,
  or roll back refs merely because the original client disconnected.
- A mixed ref state, changed out-of-band ref, missing signed candidate, or
  artifact verification failure stops automatic pointer advancement and marks
  the repository degraded for operator recovery. The old pointer and its
  verified artifacts remain intact.

Thus a crash can temporarily leave the publisher's local Git refs ahead of the
last advertised snapshot, but it cannot make the swarm advertise missing or
unverified objects. The durable transaction record makes that temporary state
recoverable without depending on whether the client received the final status.

### 12.4 Push-specific failure and security tests

Before enabling the capability, add real Git client/server tests for:

- valid fast-forward push, multi-ref atomic push, and status/sideband framing;
- wrong old OID, non-fast-forward, hidden ref, delete, oversized pack, thin
  pack, missing objects, corrupt pack, and malicious object/ref names;
- unauthorized user, unauthorized repository, TLS failure, credential
  throttling, concurrent pushes, cancellation, disconnect, and retry;
- crash before/after ref transaction, before/after signing, and before/after
  pointer publication; and
- client disconnect after publication with a fresh peer subsequently fetching
  every signed ref from the daemon.

No test may treat a successful HTTP/gRPC status as proof that a Git ref was
accepted or that a snapshot is seedable. Acceptance requires Git's own strict
checks, the existing signed-snapshot verification, and a real loopback swarm
retrieval.

## 13. Research references

These references inform the plan; the repository's existing protocol and
safety rules remain authoritative:

- Protocol Buffers overview and size/structuring guidance:
  <https://protobuf.dev/overview/> and <https://protobuf.dev/programming-guides/api/>.
- gRPC Go authentication/TLS and streaming concepts:
  <https://grpc.io/docs/languages/go/auth/> and
  <https://grpc.io/docs/languages/go/basics/>.
- RFC 7617, especially the requirement for a secure transport around Basic
  credentials: <https://www.rfc-editor.org/rfc/rfc7617>.
- OWASP Transport Layer Security guidance:
  <https://cheatsheetseries.owasp.org/cheatsheets/Transport_Layer_Security_Cheat_Sheet.html>.
- Git receive-pack protocol/capabilities and quarantine behavior:
  <https://git-scm.com/docs/git-receive-pack>,
  <https://git-scm.com/docs/protocol-capabilities>, and
  <https://git-scm.com/docs/gitprotocol-pack>.
- Reusable lifecycle patterns from `/Users/muaddib/dev/agent-mcp`: detached
  re-execution/readiness, versioned gRPC control, graceful drain, bounded
  messages, and constant-time credential comparison. Its idle timeout is
  intentionally not copied because got's daemon must remain available to seed.
