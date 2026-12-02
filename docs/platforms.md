# Platform support

`got` and `git-remote-got` target **macOS, Linux and Windows** on **amd64 and arm64**. This page
records what is verified where, and which behaviour genuinely differs between platforms. Everything
here is checked by the build itself, so the table cannot drift from the code silently: `make cross`
fails if any target stops compiling, and `make check` runs it.

## Target matrix and test status

Legend: **build** = `make cross` compiles both binaries for the target with `CGO_ENABLED=0`;
**unit** = the full `go test ./...` suite; **e2e** = `make e2e` (real `git` against local
torrents); **vet** = `go vet` including the `e2e`-tagged sources.

| target | build | vet | unit | e2e | where |
| --- | --- | --- | --- | --- | --- |
| darwin/arm64 | green | green | green | green | developer machine, `make check` / `make e2e` |
| darwin/amd64 | green | green | not run | not run | cross-compiled only; no runner in CI |
| linux/amd64 | green | green | green | green | CI `ubuntu-latest`, `make check` / `make e2e` |
| linux/arm64 | green | green | green | green | `golang:1.27` linux/arm64 container (docker on Apple silicon), loopback-only |
| windows/amd64 | green | green | green | not run | CI `windows-latest` job (`go build`, `go vet`, `go test`) |
| windows/arm64 | green | green | not run | not run | cross-compiled only; no runner in CI |

"Not run" is honest status, not a claim. A `GOOS`/`GOARCH` that differs from the host is normally
only *compiled* (and type-checked, tests included, through `go vet`), because execution needs a
matching kernel. The one exception is `linux/arm64`, which was executed through a Docker container on
Apple silicon — the same kernel family, a different architecture — for both the unit suite and the
e2e suite. Everything marked "not run" is a
target nobody has executed yet.

The e2e suite is deliberately unix-only for now: it prepends a temporary `bin` directory to `PATH`,
runs `git clone got::…` and asserts on POSIX-style process behaviour. Running it on Windows is open
work (see [Known gaps](#known-gaps)).

## What is platform-specific

Only two behaviours have no portable Go equivalent, and both sit behind build tags. There is no
other OS-specific file in the tree, and no shell is invoked by the produced binaries.

| behaviour | unix | Windows | files |
| --- | --- | --- | --- |
| exclusive cache lock (one remote helper per clone) | `flock(2)`, `LOCK_EX` | `LockFileEx`, one-byte record lock | `internal/fetch/lock_unix.go`, `lock_windows.go` |
| repository key permission gate (refuse group/other-readable) | `os.FileMode.Perm() & 0o077` | no-op, see below | `internal/identity/perm_unix.go`, `perm_windows.go` |

Shared code stays in `internal/fetch/lock.go` (opens the file, calls the tagged primitive), so the
two platforms cannot diverge in anything but the lock call itself. `TestLockRepoSerializes`
(`internal/fetch/lock_test.go`) is untagged and runs on every platform, so both backends are
exercised by whichever OS executes it.

## Windows behaviour that differs

These are real differences in what the platform can express, not bugs to be fixed:

- **File modes are not enforceable.** `os.Stat` reports `0666` for any writable file and `0444` for
  a read-only one, so there is no `0600` to check and `identity.LoadFile` cannot refuse a
  group-readable key the way it does on unix. Confidentiality of the key is an NTFS ACL property,
  which `os.FileMode` does not carry; `got` still writes the key with `0o600` and places it inside
  the repository state directory. The unix-only assertions live in `*_unix_test.go` files
  (`internal/identity/perm_unix_test.go`, `internal/publish/publish_perm_unix_test.go`).
- **No executable bit.** `internal/gitlocal` reads the mode from the worktree when it computes a
  diff, so a mode-only change is not reported on Windows. This matches canonical `git`, which needs
  `core.filemode=false` on Windows for the same reason.
- **Symlinks need a privilege.** `TestIngestRejectsSymlink` creates a link to prove the ingest path
  rejects one; without Developer Mode or an elevated token that creation fails, and the test skips
  with the reason instead of passing silently. Artifacts still reject symlinks at ingest.
- **Signals.** `os.Interrupt` is what Windows delivers (Ctrl+C); `syscall.SIGTERM` is referenced for
  parity but never raised there, so shutdown on Windows is the interrupt path.
- **A file that is still open cannot be deleted.** Unix unlinks an open file happily, so a peer that
  was never closed goes unnoticed; Windows refuses with a sharing violation, which shows up as a
  `TempDir RemoveAll cleanup` failure rather than as a leak. Every code path that opens a cache peer
  therefore closes it before returning: `fetch.Result.Close` releases the peer a fetch leaves
  serving, and `fetch.CloseSource` releases the peer and socket a discovery-backed resolver opened.
  A long-running command (`got serve`, `got seed`, `got daemon`) is the deliberate exception and
  holds its peer for as long as it runs.
- **Release archive is a `.zip`** containing `got.exe` and `git-remote-got.exe`. The `.exe`
  extension is required: git finds the remote helper through `PATHEXT`, so an extensionless
  `git-remote-got` would never be executed. Unix targets ship `.tar.gz` with the bare names.

## Requirements per platform

- **Go ≥ 1.26** (declared in `go.mod`) to build; no C toolchain — every target builds with
  `CGO_ENABLED=0`, which is what `make cross` and the release workflow use.
- **git ≥ 2.40** (`internal/gitx.MinVersion`) is a *test and interop* requirement, not a runtime
  one: `got` runs its whole local vocabulary — including `got clone`, `got pull` and `got daemon`
  — with no git on `PATH`. The paths that stay canonical-only are `upload-pack`, i.e. serving
  `git clone got://` to a third party, and `receive-pack`, i.e. a push through `got push`, which
  needs git ≥ 2.40 on both ends (the client drives `git push`; the daemon runs the plumbing).
- Nothing else: no shell, no `bash`, no unix socket, no `/tmp` assumption — temporary files come from
  `os.MkdirTemp`/`t.TempDir()`, and every path is `filepath.Join`ed.

## Verifying locally

```sh
make cross        # compiles darwin/linux/windows on amd64+arm64, then vets windows (tests included)
make check        # vet + lint + license + unit tests + cross (the gate)
make e2e          # real git over local torrents (CI runs it on macOS, Ubuntu and Windows)
make e2e-network  # real network: publish here, clone from a Linux container over the LAN
```

On a non-Windows host, `make cross` is the strongest local statement about Windows: it compiles the
Windows-only files and type-checks every Windows test file. Executing them requires the CI
`windows-latest` job.

A foreign-`GOARCH` Linux run is possible without a Linux machine, because Docker emulates the
architecture rather than the OS:

```sh
docker run --rm -e GOPATH=/gomod -e GOCACHE=/gomod/cache -e GOTOOLCHAIN=auto \
  -v gotmodcache:/gomod -v "$PWD":/src:ro -w /src golang:1.27 go test ./... -count=1
```

That is how the `linux/arm64` row above was measured.

## Cloning over a real network, not loopback

Loopback proves the protocol and hides everything that makes a network hard. The strongest
check available on a single machine is to publish here and clone from a container: a different
kernel, a different network stack, a different cache, dialling the host's LAN address.

```sh
$ make e2e-network
```

What must hold, and what the script asserts:

- the publisher listens on **every interface** (`TCP *:PORT`), because the default `--listen` is
  `:0`;
- the address it announces is the one another machine can dial — the host's own address, never
  `0.0.0.0` and never `127.0.0.1`;
- a consumer that has never seen this repository downloads the snapshot over the wire and lands
  refs identical to the publisher's, with `git fsck --strict` clean.

Real output, this repository at sequence 1 (paths shortened):

```
$ make e2e-network
e2e: building got and git-remote-got for the host and for linux/arm64
e2e: publishing /Users/you/src/gittorrent
share gotp1:ATR7d6BG9z6QA7HTzGSra06RrdBa-b5NLN8JuH22npCwAbETFBSm3fQrjpki4J9bBdFMDXbQAQTAqACJ6XE
repository got1gr5xpicg647jaa5r2pggjk3lj2i23uc27g7e2lg7bg4h3nu6scya
sequence 1
e2e: announces 192.168.0.137:59761 (dialable, not loopback, not wildcard)
e2e: listen sockets for pid 23118:
got     23118 muaddib   10u  IPv4 0xe7f11cdebeed0e36      0t0  TCP *:59761 (LISTEN)
got     23118 muaddib   11u  IPv6 0x9b4f176dcab3ad1f      0t0  TCP *:59761 (LISTEN)
got     23118 muaddib   12u  IPv4 0xf2e8eb78aad4c08f      0t0  UDP *:59761
got     23118 muaddib   13u  IPv6 0x75500683239ca9fe      0t0  UDP *:59761
e2e: cloning inside golang:1.27, dialing 192.168.0.137:59761
Cloning into '/e2e/clone'...
remote origin got::follow:gotp1:ATR7d6BG9z6QA7HTzGSra06RrdBa-b5NLN8JuH22npCwAbETFBSm3fQrjpki4J9bBdFMDXbQAQTAqACJ6XE
e2e: refs downloaded:
refs/heads/main 6ba8374650d9eccdb82832376699c12a3aa198c6
refs/remotes/origin/HEAD 6ba8374650d9eccdb82832376699c12a3aa198c6
refs/remotes/origin/main 6ba8374650d9eccdb82832376699c12a3aa198c6
refs/tags/v0.1.0 fa220af9be3cdd2ccd78507f821918febd6ab01e
refs/tags/v0.1.1 5720614d601a7a7c2546b8da45922d23c033d3e4
refs/tags/v0.1.2 880aa2cd33c45d9935fc5234760ce8d83ea52246
e2e: downloaded refs equal the published repository
e2e: OK: cross-machine clone verified (6ba8374650d9eccdb82832376699c12a3aa198c6)
```

The two `192.168.0.137` lines are the point of the exercise: the publisher is bound to the
wildcard and still tells the world an address a stranger can dial. What this cannot prove is that
a host **outside** the LAN can reach it — that depends on the router forwarding the port, which no
client can arrange for you. [`docs/seeding.md`](seeding.md) §2 states that limit, and
`make e2e-nat` below is where the router gets involved.

## Crossing a real NAT, not a directly-connected LAN

The check above puts both ends on one flat LAN: no masquerading, no port forward, nothing between
the publisher and the consumer. A home or office network is not flat, and the publisher's own
announcement is the first casualty — behind a NAT the address it can honestly name is its private
one, which no stranger can dial.

```sh
$ make e2e-nat
```

Three network namespaces inside a throwaway privileged container:

```
wan (198.51.100.2) ─── router (198.51.100.1 / 10.9.0.1) ─── lan (10.9.0.2)
```

The router masquerades outbound traffic, forwards TCP 7000 to the publisher at `10.9.0.2:6881`,
drops private addresses arriving from outside, and deliberately **does not hairpin** — the
condition behind [#12](https://github.com/pijalu/gittorent/issues/12). Nothing on the host's
network is touched: every interface lives inside the container's own kernel.

```
$ make e2e-nat
nat: building got for the host (initialisation) and for linux/arm64 (the container)
nat: preparing a bare copy of /Users/you/src/gittorrent
nat: running the namespaces inside alpine:3.20 (privileged: namespaces, nftables, ip_forward)
nat: router: masquerade on wan0, forward 7000 -> 10.9.0.2:6881, no hairpin
nat: lan reaches wan and is masqueraded
share gotp1:AYV5N_lBGSSM2PGXWlFreJKg01MnBD8hU2b9TCx_Dku1AQhGbV55pL3quPnHSuUOJCPXg7hFAQQKCQACGuE
repository got1qv4tp6kbdesizwhrs5nfc23yskqnguzhaq7scu3g7vgcy7yojo2q
sequence 1
nat: announced seed address: 10.9.0.2:6881
nat: announce is the private LAN address, as a host behind a NAT should
nat: private announced address 10.9.0.2:6881 is unreachable from wan, as expected
nat: no hairpin: the publisher cannot reach itself through the external address
nat: cloning from wan through the forwarded port 198.51.100.1:7000
Cloning into '/tmp/clone'...
remote origin got::follow:/tmp/pointer.json
nat: cache written by the download:
4960	/tmp/clonecache
nat: port forward carried 14 packets
nat: OK: cloned through a NAT and verified (9d752a524f4976f95a56db42bd4f75f9089b2e7f, via 198.51.100.1:7000)
```

Read it as four separate claims, each asserted rather than assumed:

- **the announcement is honest, not optimistic.** Behind the NAT the publisher names
  `10.9.0.2:6881`, its private address; it prints neither `0.0.0.0` nor a public address it does
  not have.
- **the private address is genuinely unreachable from outside.** The script dials it from the wan
  side and requires failure, so the port forward cannot be decorative.
- **the router does not hairpin.** The publisher cannot reach its own service through the external
  address, which is why a seeder must not dial the address it announces.
- **a clone crosses the NAT and verifies.** Refs and HEAD land equal to the published repository,
  `git fsck --strict` is clean, and the forward's own packet counter confirms the bytes went
  through it (14 packets) rather than arriving some shorter way.

The script keeps the binaries on the host mount and everything `got` touches on the container's
own filesystem: a pack written through a bind mount can read back truncated, and the torrent
database is `mmap`'d, which faults outright. The repository is copied in at the start, which is
also why the paths below `/tmp` are the ones in the transcript.

What this still does not prove: a real ISP, real NAT implementations that differ from `nftables`
(cone, symmetric, carrier-grade), and the automatic port mapping a home router is supposed to
install. The first two stay unproven by construction; the third is proven next.

## Asking the router for a port, like a home router does

`docs/seeding.md` promises that a publisher behind a home router seeds without touching the router,
because the BitTorrent client asks for a port mapping over UPnP. That promise used to rest on code
compiling: on every machine this project is developed on there is no gateway to ask, so discovery
returned nothing and nothing happened.

`make e2e-nat` now runs that half as well. A test-only gateway
(`internal/testigd`, driven by the `testigd` command) runs inside the router namespace and behaves
like a router: it answers the SSDP search, serves a device description, reports its external address
over `GetExternalIPAddress`, and — the part that makes the test real — installs an actual `nftables`
DNAT rule for every port it is asked to map.

```
nat: announced seed addresses: 10.9.0.2:6882 198.51.100.1:6882
nat: the gateway's own account of the exchange:
testigd: ssdp: answered M-SEARCH from 10.9.0.2:40965
testigd: http: served the device description
testigd: ssdp: answered M-SEARCH from 10.9.0.2:48864
testigd: http: served the device description
testigd: soap: mapped UDP 6882 -> 10.9.0.2:6882
testigd: soap: mapped TCP 6882 -> 10.9.0.2:6882
nat: announce carries the gateway's external address 198.51.100.1:6882
nat: cloning from wan with only the share string (no --peer, no address typed)
Cloning into '/tmp/clone2'...
remote origin got::follow:gotp1:AZzSYZqRtnrtzOyk2EfnXIi9qsZIyYMlPGHemwj5hLxAAvOFJ37oGY793jfF7sOIg3gZ8ppPAgQKCQACGuIExjNkARri
nat: OK: a publisher behind a NAT became reachable through its own UPnP mapping (468b00aaef522190c3dd02f56e4afd163bef084b)
```

Four things are asserted here, and the third is the one that could quietly be a lie:

- **the publisher asks.** No `--peer`, no hand-written forward: the mapping exists because the
  publisher requested it for the port it listens on.
- **the gateway reports the address that matters.** The announce list carries
  `198.51.100.1:6882`, the gateway's external address, next to the private `10.9.0.2:6882`. Before
  the mapping existed this publisher announced only the private address, which is unreachable.
- **the mapping is load-bearing.** Nothing else forwards 6882, and the private address is confirmed
  unreachable from the wan side, so the clone could not have arrived any other way.
- **the consumer needs nothing but the share string.** The clone runs with `--offline` and no hint;
  it verifies against the signed refs and `git fsck --strict` is clean.

What this still does not prove: a real router's quirks (some report a double NAT address, some
require the description over `WANPPPConnection`, many rate-limit control requests), NAT-PMP, and
mapping renewal after a lease expires. It proves the protocol path this tool relies on end to end,
against a gateway that changes the network rather than pretending to.

## Talking to a BitTorrent client that is not this codebase

Every test above, and the whole suite, runs `got` on both ends — which means both ends share
`github.com/anacrolix/torrent`. A mistake in how the tool frames a torrent would be made and
accepted by the same library, and the test would pass. Whether this speaks BitTorrent, rather than
a private dialect of it, needs a client nobody here wrote.

```sh
$ make e2e-interop
```

The script publishes with `--chunk-bytes 64k` so the publication is 45 chunk packs instead of one,
starts a minimal BEP-3 tracker, and gives `aria2c` the **seeder's own torrent files** with an
announce URL added. The info dictionary is copied byte for byte: the info-hash is the identity the
seeder serves by, so rewriting it would hand aria2 a torrent no one is seeding. aria2 runs with
`--enable-dht=false --bt-enable-lpd=false`, so the tracker really is the only way it finds the
seeder.

```
interop: seeder is 192.168.0.137:56847
interop: seeder stages 45 chunk packs, each with its own torrent
interop: starting the tracker on 192.168.0.137
announce http://192.168.0.137:56974/announce
interop: rewrote 46 of 46 torrents to point at the tracker
interop: downloading with aria2c in alpine:3.20
b0667e|OK  |    78KiB/s|/dl/chunk-fc2b71eec082cdd064f29d6a68dc172d4dbcac034eccda8493413dc61283b2d5.pack
02dfe8|OK  |    11KiB/s|/dl/got1agfokvrztjy4vncxlfn2gmimqlfjkcqofqxocjcsw62hsl7dhqya.1.snapshot.json
interop: all 46 files are byte-identical after transfer through aria2c
interop: OK: an independent BitTorrent client fetched a got publication
```

46 files, because a publication is its 45 chunk packs plus the signed snapshot manifest. Every one
is compared by SHA-256 against the publisher's own copy, and a missing file fails rather than
comparing equal.

What this proves: the wire protocol, the torrent framing, the piece size, and the tracker announce
path are standard enough for a mainstream client to fetch a publication byte for byte. What it does
not prove: interoperability with clients that only speak magnet/DHT (aria2 was given torrent files),
swarm behaviour with many outside peers (all of them are local here), and trackerless publication on
mainnet scale.

## Known gaps

- **A DHT test used to fail only in a container, and no longer does.** The `linux/arm64` container
  used to report `TestResolveRejectsEquivocalItem` failing with `no dht node answered a put` plus the
  library's `KRPC error 302: sequence number less than current`. That put path was reworked (bounded
  retries and a quieter logger, so a rejected put is retried instead of racing the fixture), and the
  test now passes in the same container — `go test ./internal/dhtx -run
  TestResolveRejectsEquivocalItem -count=3` is green, and so is the whole suite. If you see that
  message again it is a regression in the DHT publish path, not a platform difference.
- **e2e on Windows is not wired up.** The suite rewrites `PATH` and shells out to `git`; making it
  platform-neutral is follow-up work. Windows coverage today is build + vet + unit tests.
- **No native runner for darwin/amd64 or windows/arm64.** Those two are proven to compile and are
  type-checked, nothing more. linux/arm64 runs in a container, which is close but not identical:
  the container's network namespace and timing are not a native host's.
- **`got diff` mode changes** are invisible on Windows (see above); a documented consequence of the
  platform, not an unimplemented feature.
