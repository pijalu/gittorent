# Licensing

## Project license

`got` is free software: you can redistribute it and/or modify it under the terms of the
**GNU General Public License, version 3 or (at your option) any later version** (SPDX:
`GPL-3.0-or-later`).

- Full text: [`LICENSE`](../LICENSE) — verbatim `https://www.gnu.org/licenses/gpl-3.0.txt`
  (35149 bytes, 674 lines, sha256 `3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986`).
- Every `.go` file outside `research/` carries the machine-readable header:

  ```go
  // Copyright (C) 2026 Pierre Poissinger
  // SPDX-License-Identifier: GPL-3.0-or-later
  ```

- `research/` (feasibility evidence and the completed proof-of-concept) is exempt from the
  header requirement: it is provenance, not shipped code, and is not part of any built binary.
  It is nevertheless covered by the project license like everything else in the repository.

### Why GPL-3.0-or-later

The project ships links to the GPLv3-compatible Go dependency set below and does not link any
GPLv2-only, AGPL, SSPL or proprietary code. The separately documented tracker URL snapshot is
bundled data, not upstream code. GPLv3 is also the license that keeps the
distributed binaries (which link the MPL-2.0 `anacrolix/torrent` stack and the Apache-2.0
OpenTelemetry stack) redistributable without extra grant conditions.

### Obligations that follow

1. **Source availability.** Distributing binaries of `got` obliges you to make the complete
   corresponding source available under GPLv3 (GPLv3 §6). Publishing this repository satisfies
   that for unmodified builds.
2. **No additional restrictions.** Binaries may not add terms that restrict the recipients'
   GPLv3 rights (§10); this is why no license-acceptance gate, telemetry opt-out or
   field-of-use limit may be added to the CLIs.
3. **Notices.** Copyright, patent and warranty notices of bundled dependencies must be
   preserved (see the per-license obligations below). `LICENSE` must ship with every
   distribution.
4. **Patents.** GPLv3 §11 grants a patent license to recipients of the code. Do not contribute
   code you cannot license that way.

## Enforcing the project side

```sh
make license     # LICENSE exactness + SPDX header presence, part of `make check`
```

`scripts/license-check.sh` verifies the LICENSE digest, size, line count and first/last line
against the canonical GNU text, and requires `// SPDX-License-Identifier: GPL-3.0-or-later`
within the first five lines of every tracked non-`research/` Go file. It is offline and
needs no network access.

The dependency audit below is **not** machine-verified — a module's license text is not
available through the module proxy in a stable form, so the check stays a documented audit.
Re-run the audit (`§ Re-running the audit`) whenever a dependency is added, removed or bumped,
and update this file in the same commit.

## Bundled tracker-list data

`internal/trackerlist/trackers_best.txt` is a 20-entry snapshot of
[`ngosang/trackerslist`](https://github.com/ngosang/trackerslist), taken from upstream commit
`71e1b74deb6fbf3ed20cf8e37c39c3d90e2da24e` (2026-12-03). Only the endpoint URLs and their order
are bundled; no upstream scripts or code are imported. The local comment header records that
provenance. Upstream's GPLv2 license is preserved verbatim at
[`third_party/ngosang-trackerslist/LICENSE`](../third_party/ngosang-trackerslist/LICENSE)
(18046 bytes, 339 lines, sha256
`db296f2f7f35bca3a174efb0eb392b3b17bd94b341851429a3dff411b1c2fc73`), and release archives
include that directory. `make license` checks this digest as well as the project license.

## Dependency audit

Basis: modules whose packages actually compile into project commands (including `gotdocs`) or
tests — the union of `go list -deps ./...` module paths. The current host graph has 92 paths, one
of which is this repository's own module, so **91 dependencies** are classified below
(15 + 43 + 19 + 2 + 3 + 9). This recount also classifies `golang.org/x/term`, which the previous
host-graph list omitted.
Modules that appear only in the `go list -m all` graph are neither built nor distributed and are
listed separately in `§ Graph-only modules`.

License detection: the `LICENSE*` / `COPYING*` / `LICENCE*` files inside each module in
`$(go env GOMODCACHE)`, classified by their opening text; every non-trivial case was opened and
read by hand.

### Apache-2.0 (15)

`github.com/anacrolix/btree`, `github.com/go-git/go-billy/v6`, `github.com/go-git/go-git/v6`,
`github.com/go-logr/logr`, `github.com/go-logr/stdr`, `github.com/google/btree`,
`github.com/mschoch/smat`, `github.com/pjbgf/sha1cd`, `github.com/RoaringBitmap/roaring/v2`,
`go.opentelemetry.io/auto/sdk`, `go.opentelemetry.io/otel`, `go.opentelemetry.io/otel/metric`,
`go.opentelemetry.io/otel/trace`, `google.golang.org/genproto/googleapis/rpc`,
`google.golang.org/grpc`.

GPLv3-compatible (Apache-2.0 is explicitly listed as compatible by the FSF and by Apache's own
compatibility notes). Obligation: keep `NOTICE` contents if a distributed form includes them,
and preserve the license text. We do not modify these packages.

### MIT (43)

`github.com/alecthomas/atomic`, `github.com/anacrolix/chansync`, `github.com/anacrolix/envpprof`,
`github.com/anacrolix/go-libutp`, `github.com/anacrolix/go-utp`, `github.com/anacrolix/missinggo`,
`github.com/anacrolix/missinggo/perf`, `github.com/anacrolix/missinggo/v2`,
`github.com/anacrolix/stm`, `github.com/benbjohnson/immutable`, `github.com/cespare/xxhash/v2`,
`github.com/dustin/go-humanize`, `github.com/huandu/xstrings`, `github.com/kevinburke/ssh_config`,
`github.com/klauspost/cpuid/v2`, `github.com/mr-tron/base58`,
`github.com/multiformats/go-multihash`, `github.com/multiformats/go-varint`,
`github.com/pion/datachannel`, `github.com/pion/dtls/v3`, `github.com/pion/ice/v4`,
`github.com/pion/interceptor`, `github.com/pion/logging`, `github.com/pion/mdns/v2`,
`github.com/pion/randutil`, `github.com/pion/rtcp`, `github.com/pion/rtp`, `github.com/pion/sctp`,
`github.com/pion/sdp/v3`, `github.com/pion/srtp/v3`, `github.com/pion/stun/v3`,
`github.com/pion/transport/v3`, `github.com/pion/transport/v4`, `github.com/pion/turn/v4`,
`github.com/pion/webrtc/v4`, `github.com/protolambda/ctxlock`, `github.com/rs/dnscache`,
`github.com/sergi/go-diff`, `github.com/tidwall/btree`, `github.com/yuin/goldmark`,
`go.etcd.io/bbolt`, `lukechampine.com/blake3`, `google.golang.org/protobuf`.

GPLv3-compatible. Obligation: preserve copyright and permission notices in source
distributions. (`github.com/pion/*` also ships a `LICENSES/` directory for its sub-dependencies;
those texts ride along with the module cache and are not needed for our binary distribution, but
do not delete them from vendored copies.)

### BSD-3-Clause (19)

`github.com/bahlo/generic-list-go`, `github.com/bits-and-blooms/bitset`, `github.com/bradfitz/iter`,
`github.com/cloudflare/circl`, `github.com/edsrzf/mmap-go`, `github.com/go-git/gcfg/v2`,
`github.com/google/go-cmp`, `github.com/google/uuid`, `github.com/ProtonMail/go-crypto`,
`github.com/spaolacci/murmur3`, `github.com/wlynxg/anet`, `golang.org/x/crypto`,
`golang.org/x/exp`, `golang.org/x/net`, `golang.org/x/sync`, `golang.org/x/sys`,
`golang.org/x/term`, `golang.org/x/text`, `golang.org/x/time`.

GPLv3-compatible. Obligation: do not use the names of the copyright holders or contributors to
endorse derived products; retain the notice and disclaimer.

### BSD-2-Clause (2)

`github.com/emirpasic/gods`, `github.com/pkg/errors`. GPLv3-compatible; retain the notice.

### ISC (3)

`github.com/coder/websocket`, `github.com/davecgh/go-spew`, `github.com/go-llsqlite/crawshaw`.

`go-llsqlite/crawshaw` is David Crawshaw's ISC-licensed Go binding around the **SQLite**
amalgamation, which is in the **public domain** (SQLite blessing); no attribution obligation,
the ISC notice applies to the binding only. ISC is GPL-compatible (equivalent in effect to MIT).
Obligation: retain the copyright and permission notice.

### MPL-2.0 (9)

`github.com/anacrolix/dht/v2`, `github.com/anacrolix/generics`, `github.com/anacrolix/log`,
`github.com/anacrolix/mmsg`, `github.com/anacrolix/multiless`, `github.com/anacrolix/sync`,
`github.com/anacrolix/torrent`, `github.com/anacrolix/upnp`, `github.com/go-llsqlite/adapter`.

MPL-2.0 is GPLv3-compatible through its secondary-license clause (§3.3, Exhibit B: MPL-2.0 code
that is not marked "Incompatible With Secondary Licenses" may be distributed under GPLv3).
We do not modify these packages, so no MPL source-availability obligation is triggered beyond
shipping their source (they are unmodified upstream modules, pinned in `go.mod`/`go.sum`).

> Audit note: `github.com/go-llsqlite/adapter@v0.0.0-20230927005056-7f5ce7f0c916` ships **no
> license file** in the module zip. Its upstream repository
> (`github.com/go-llsqlite/adapter`, `main`) contains `LICENSE` = MPL-2.0
> (GitHub license API: `spdx_id: MPL-2.0`), so it is recorded as MPL-2.0. This is the only
> build dependency whose license could not be read from the module cache.

### The go-git backend pin (plan.md §3.4)

`github.com/go-git/go-git/v6 v6.0.0-beta.1` is a **pre-release** pin and the only one in the
build: v5 is the last GA line, but v6 is where upstream development lives, so pinning v5 would
buy a stable API at the cost of a branch that will not receive the compatibility work this
project depends on. The backend itself only uses the core API (`PlainInit`, `PlainOpen`,
`Worktree`, `Repository.Log`), which is the part of v6 least likely to move.
The pin is exact (no `@latest`, no branch), `go.sum` fixes the bytes, and bumping it is an audit
event like any other dependency change: re-read `COMPATIBILITY.md` for the porcelain the backend
uses, re-run `make check`/`make e2e`, and update this file and plan.md §3.4 in the same commit.
The beta is a licence-audit non-event: go-git and go-billy/v6 are Apache-2.0, GPLv3-compatible,
unmodified, and carry no field-of-use or additional-restriction terms. The rest of the tree
(`go-crypto`, `gcfg/v2`, `circl`, `gods`, `ssh_config`, `go-diff`, `sha1cd`, and the Windows-only
`go-winio`) was classified above from its own license files; none is copyleft beyond
Apache-2.0/BSD/MIT and none is patched by this project.

`github.com/Microsoft/go-winio` is imported only under `//go:build windows` for named-pipe IPC
and is now also a direct dependency of the local daemon client (`internal/daemon`); MIT,
audited from the module cache. It stays out of the linux/darwin binaries the release workflow
publishes (build-tagged imports only).

### The daemon control-protocol stack (plan/daemon.md §7)

`google.golang.org/grpc` (Apache-2.0) and `google.golang.org/protobuf` (Go BSD-3-Clause) are
the daemon's typed control channel; `google.golang.org/genproto/googleapis/rpc` (Apache-2.0)
rides in as grpc's status/errors dependency. None is patched; all three are pinned exactly in
`go.mod`/`go.sum`. The generated bindings in `internal/gotd/v1` are checked in and reproducible
with the pinned pipeline in the Makefile: `buf` v1.75.0, `protoc-gen-go` matching the protobuf
runtime version, and `protoc-gen-go-grpc`, all installed by `make tools` — they are build-time
tools, not linked dependencies. `make proto` re-lints (`buf lint`) and regenerates them.
`github.com/Microsoft/go-winio` stays Windows-only (named-pipe dial/listen for gRPC local IPC).

### The documentation generator

`github.com/yuin/goldmark` v1.7.13 (MIT) renders the canonical Markdown with GFM extensions and
stable heading IDs. Its copyright and permission notice were read from the module's `LICENSE` in
the module cache. `golang.org/x/net/html` (BSD-3-Clause), now a direct dependency, parses and renders
HTML for link rewriting and the generated-artifact crawl. Both are pinned in `go.mod`/`go.sum`, used
by `cmd/gotdocs` and its tests, and unmodified. They build the local documentation artifact; the
Goldmark renderer and `x/net/html` parser are not linked into the released `got` or
`git-remote-got` binaries.

### No other licenses

No GPL-2.0-only, LGPL, AGPL, SSPL, Commons-Clause, "non-commercial" or proprietary code is
compiled into the binaries. Nothing in the build graph is licensed under terms that are
incompatible with GPLv3.

## Graph-only modules

The remaining modules in `go list -m all` are not imported by any built package: they exist
because upstream modules declare them (optional storage backends, CLI helpers, test-only
dependencies of dependencies). They are not distributed in our binaries and are not part of
`got`'s source. Recorded for completeness, highest-risk items only:

| Module | License | Note |
|---|---|---|
| `github.com/hashicorp/golang-lru` | MPL-2.0 | read from module cache |
| `github.com/kr/logfmt` | MIT (in `Readme`) | no `LICENSE` file; notice is in the README |
| `github.com/multiformats/go-base36` | MIT | module zip not present in the local cache; upstream repo is MIT |
| `github.com/anacrolix/{args,backtrace,gostdapp,lsan,publicip}` | unverified | no license file in the module zip, GitHub license API returned no data during the audit; none of them are compiled into the binaries |
| `github.com/anacrolix/squirrel` | MPL-2.0 | SQLite-backed storage adapter, unused |

If any of these ever becomes a real dependency, its license must be re-checked and moved into
the build-dependency section above before it ships.

## Contributions

By contributing you agree to license your contribution under `GPL-3.0-or-later`. There is no
CLA and no copyright assignment. Every new `.go` file must start with the SPDX header; `make check`
fails without it.

## Re-running the audit

```sh
# modules actually compiled into binaries and tests
go list -deps -f '{{with .Module}}{{.Path}}{{end}}' ./... | sort -u > /tmp/builddeps.txt

# license files per module, in the module cache
go mod download -json all | grep -E '"(Path|Dir)"' | paste - -
# then read LICENSE*/COPYING*/LICENCE* inside each module directory
```

For a module whose zip has no license file, check the upstream repository directly:

```sh
curl -fsS https://api.github.com/repos/<owner>/<repo>/license | grep -o '"spdx_id":"[^"]*"'
```
