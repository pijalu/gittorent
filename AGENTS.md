# AGENTS.md

Project: **`got` — Git Over Torrent**. Signed, immutable snapshot distribution for public read-only Git repositories.
Read before changing anything: [`docs/feasibility.md`](docs/feasibility.md) (evidence-backed spec) and [`docs/plan.md`](docs/plan.md) (normative decisions, milestones, contracts).

## Ground rules

- **Two backends, one boundary (plan.md §3.4).** Local Git work — init, object/ref reading, the
  index, the worktree, commit/branch/tag bookkeeping, status, log, diff, remote bookkeeping — is
  done in-process with `go-git` through `internal/gitlocal`. Canonical Git stays the authority for the operations whose
  bytes are published or verified: `pack-objects` and `index-pack` (`internal/gitx/pack.go`),
  `fsck --strict` and `upload-pack` (`internal/gitx/repo.go`), plus bundle create/verify when M8
  lands — all reached through `internal/gitx` with argument arrays, never a shell string. Never
  reimplement pack/object/transport logic in either backend. Rationale:
  `go-git` keeps `got` a self-contained single binary with no `git` on `PATH` for everyday use,
  while the reference implementation still produces and checks the bytes a snapshot signs —
  reimplementing those would put unverified object encoding under the trust anchor. This replaces
  the earlier blanket "never `go-git` in the critical path" rule; the split is enforced by
  `TestGoGitStaysBehindTheBoundary` (`internal/gitlocal/boundary_test.go`, run by `make check`),
  not by memory.
- **Interop with canonical Git is a requirement, not a side effect.** A repository `got` writes
  through `internal/gitlocal` must be usable by canonical `git` without repair, and a repository
  canonical `git` writes — including a bare mirror materialised from verified chunks — must be
  readable through it. Every operation added to the backend needs a test in both directions
  (`git fsck --strict` clean outbound, `git rev-parse`/`git log` agreement inbound) in
  `internal/gitlocal/porcelain_test.go`, and any go-git compatibility gap that breaks a direction is
  a defect to fix or gate, not a footnote. The current set — `init` (with `--branch`/`--bare`),
  `add`, `status`, `commit` (with `--amend`), `log`, `diff` (worktree, `--cached`, revisions),
  `show`, branch/`checkout`/`switch`, `merge` (fast-forward only), tag, remote, and `clone` of a
  local path — is reachable as `got init/add/status/commit/log/diff/show/branch/checkout/switch/
  tag/merge/remote` (`cmd/got/local.go`), each with its own help topic (`cmd/got/help.go`), and a
  round-trip `git clone`
  of a backend-built repository plus a published-and-cloned go-git-authored one
  (`internal/gitlocal/roundtrip_test.go`, `internal/fetch/gogit_author_test.go`) are part of the gate.
- **Never publish a live `.git` directory.** Only content-addressed chunk packs built from an explicit ref allowlist (`refs/heads/*`, `refs/tags/*`), into a staging dir.
- **Immutability first.** Artifacts are immutable content-addressed chunk packs (one self-contained Git pack per torrent, named after the SHA-256 of its bytes) and the signed snapshot is published as its own immutable torrent; the only mutable thing is the pointer. Freshness is `sequence`, never timestamps.
- **Reuse is a requirement, not an optimisation.** A chunk's name is its content address, so two repositories holding the same objects must derive the same torrent info-hash. Never let local state (pack layout, compression config, ordering) leak into published chunk bytes; a fork must seed the packs it shares with its upstream (plan.md §3.2d).
- **Verify before use, in this order:** signature → repository/format → sequence monotonicity → per-chunk info-hash + sha256/size → `git index-pack` per chunk + `git fsck --strict` → applied refs equal the signed refs map.
- **Public, read-only.** `git push` fails with a clear message. No access-control claims.
- **A locator is a hint.** A pointer or a magnet link only says *where* bytes are; the signature and the signed digests say *what* they are. Magnet v1 (plan.md §3.2c) must never be allowed to weaken that: reject unknown/unsupported URI parameters loudly instead of ignoring them.
- **Every holder announces.** A process that has verified bytes serves them and, when discovery is
  on, announces them (`internal/swarm.Announces`: immediate, 30-minute cadence, deregistration on
  exit). Peer sets are merged per artifact info-hash from every source and capped
  (`internal/swarm.Normalize`); "no peers yet" is a bounded wait when discovery exists, never a
  fatal error, and never an integrity failure.
- **Discovery is never a trust anchor.** Anything that finds content — pointer, magnet, DHT item, PEX, peer hint — may only decide *what to request*. Nothing on a discovery path may construct a snapshot, mutate the mirror, or advance client state before the verification order above completes (plan.md §9.4), and no new verification step may be inserted before it. Availability failures are never reported as integrity failures, or the reverse.
- **No servers in the path.** No tracker, webseed, HTTP pointer feed, relay, official seeder, account or central index, at any milestone (plan.md §7, §9.1, §9.9). If a change needs one to work, the change is wrong.
- **Refuse unsupported inputs loudly:** SHA-256 repos, shallow/partial repositories, alternates, symlinks in artifacts, thin packs, LFS payload expectations, oversized metainfo.

## Layout

```
cmd/got/                CLI: init, publish/serve/seed, clone, resolve, version, help, and the local
                        Git vocabulary: add/status/commit/log/diff/show/branch/checkout/switch/
                        tag/merge/remote — every command with its own help topic
cmd/git-remote-got/     Git remote helper (capabilities, option, connect git-upload-pack)
internal/gitx/          canonical git exec wrappers (rev-parse, refs, pack-objects, index-pack,
                        fsck, upload-pack) — the bytes got publishes and verifies
internal/gitlocal/      go-git backend for local repository operations: discovery (worktree, bare,
                        subdirectory) with SHA-256/alternates/shallow refusal, init with
                        branch/bare control, status, log, add/commit (amend), diff (revisions,
                        index, worktree), show, branch/checkout/switch, fast-forward merge, tag,
                        remote, local clone, identity; no pack, fsck or wire protocol
internal/identity/      Ed25519 key gen/load, repository ID (got1 + base32)
internal/snapshot/      snapshot v1 schema, canonical bytes, sign/verify
internal/chunk/         content-addressed chunk plan, pack bytes, publish-side verification
internal/artifact/      staging, sha256, v1 torrent metainfo creation
internal/torrentx/      anacrolix/torrent client config: hybrid peer (download + serve),
                        seeder, BEP-9 metadata exchange
internal/swarm/         swarm policy: peer-set merge/cap/validation, announce loop
                        (cadence + deregistration); consumed by fetch/publish/seed
internal/seed/          serve and announce everything a client cache holds (`got seed`)
internal/pointer/       pointer Resolver interface: file, http, (dht)
internal/magnet/        magnet v1 link parse/encode + BEP-9 resolver (fetch.Source)
internal/state/         publisher state (<git-dir>/got) + client cache state
internal/version/       build version (linker stamp → module version → devel)
internal/publish/       plan → chunk → verify → metainfo → sign → seed → pointer
internal/fetch/         resolve → verify → download chunks → index-pack → mirror → upload-pack
internal/helper/        remote-helper protocol loop
```

Dependency direction: `cmd` → `internal/{helper,publish,fetch}` → shared packages. No package imports `cmd`.

## Commands

```sh
make build       # build ./bin/got and ./bin/git-remote-got (version stamped from git describe)
make install     # go install both CLIs into GOBIN (default GOPATH/bin), version stamped
make tools       # install the pinned lint toolchain into GOBIN (staticcheck, gocognit, gocyclo)
make test        # go test ./... -count=1
make lint        # staticcheck + gocognit/gocyclo + file-size budget
make loc         # file-size budget: warn > 500 lines, fail > 1000
make license     # GPLv3 LICENSE text + SPDX headers on tracked non-research Go files
make check       # vet + lint + license + tests (must be green before commit)
make e2e         # end-to-end clone/fetch/pull tests against real git (loopback torrents),
                 # including the ID-only multi-seeder clone over a private DHT
```

Requires: `go` ≥ 1.27, `git` ≥ 2.40 on `PATH`. Run `make tools` once per toolchain bump;
`make lint` (and therefore `make check`) fails with `run 'make tools'` if the pinned binaries
are absent.

## Dev tooling (pinned)

The lint gate is only meaningful if it is the *same* gate locally and in CI, so the versions live
in the Makefile and nowhere else. `.github/workflows/*.yml` install nothing themselves: they run
`make tools`, and `make lint` invokes the installed binaries by absolute `$(GOBIN)` path so a
`staticcheck` earlier on `PATH` cannot satisfy the gate.

| tool | pinned version | source of truth | installed as |
| --- | --- | --- | --- |
| `staticcheck` | `v0.8.2` | `https://github.com/dominikh/go-tools` tag `v0.8.2` | `honnef.co/go/tools/cmd/staticcheck@v0.8.2` |
| `gocognit` | `v1.3.0` | `https://github.com/uudashr/gocognit` | `github.com/uudashr/gocognit/cmd/gocognit@v1.3.0` |
| `gocyclo` | `v0.6.0` | `https://github.com/fzipp/gocyclo` | `github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0` |

Rules:

- **Tags only, never `@latest`.** A floating lint gate makes a green build unreproducible.
- `github.com/dominikh/go-tools` declares the module `honnef.co/go/tools`, so its tag `v0.8.2` is
  `honnef.co/go/tools@v0.8.2` on the module proxy; installing by module path + tag is the same
  code as cloning the repo at the tag and building `./cmd/staticcheck`. The GitHub repo stays the
  documented source of truth for the pin.
- `make tools` re-verifies the installed binaries with `go version -m` and fails on a mismatch:
  module-version installs have no lock file to lean on.
- Dev tools are **not** module dependencies. They are installed with `go install pkg@version`,
  which never edits `go.mod`/`go.sum`, so they stay out of the GPL dependency audit in
  [`docs/licensing.md`](docs/licensing.md).
- Bumping a pin is one commit touching the Makefile version pair only; CI follows automatically.
- Workflow syntax is validated with actionlint before pushing:
  `go run github.com/rhysd/actionlint/cmd/actionlint@latest -color` (must exit 0).

## Install & release

The module path is `github.com/pijalu/gittorent`, which **must stay byte-equal to the repository
path** (`github.com/pijalu/gittorent`); Go resolves `go install` through that path, and a mismatch
only surfaces as a confusing `not found` at install time. No major-version suffix is used while
the module is `v0`/`v1`; a `v2`+ tag requires a `/v2` module path change.

Users install without a checkout:

```sh
go install github.com/pijalu/gittorent/cmd/got@latest
go install github.com/pijalu/gittorent/cmd/git-remote-got@latest
```

That only works when a **semver tag exists on the pushed default branch**. With no tag, `@latest`
fails with `no matching versions for query "latest"`; only an explicit pseudo-version resolves,
and only after the proxy has fetched the commit once.

Release procedure (releasing *is* tagging — `.github/workflows/release.yml` keys off the tag):

1. `make check` and `make e2e` green on `main`, working tree clean, `main` pushed.
2. Annotated tag on `main`: `git tag -a vX.Y.Z -m "got vX.Y.Z: <headline>"`.
3. `git push origin main vX.Y.Z`. The `release` workflow then runs the gates on `ubuntu-latest`
   and `macos-latest`, cross-builds `got`/`git-remote-got` for linux and darwin on amd64 and arm64
   with the tag stamped in, publishes `got-vX.Y.Z-<os>-<arch>.tar.gz` plus a `SHA256SUMS` file, and
   creates the GitHub release with generated notes. A red gate publishes nothing.
4. Verify the module proxy picked the tag up:

   ```sh
   curl -fsS https://proxy.golang.org/github.com/pijalu/gittorent/@latest   # {"Version":"vX.Y.Z",...}
   GOBIN=$(mktemp -d) GOMODCACHE=$(mktemp -d) go install github.com/pijalu/gittorent/cmd/got@latest
   ```

   The proxy resolves a new tag within minutes. Caveat: querying `@latest` before the first tag
   caches a *not found* for that path, and the proxy keeps serving it for several minutes after
   the tag appears; `@v/list` and `@v/vX.Y.Z.info` turning 200 is the signal to retry `@latest`.
   Never "fix" a slow `@latest` by re-tagging — a published tag is immutable, publish a new patch
   version instead.
5. `got version` reports the linker stamp, else the module version the go command embeds for
   `go install module@version`, else `devel` (plain source build). The stamp is verified by
   `internal/version` tests and by the release workflow's stamp assertion.

## Project site (GitHub Pages)

The site is plain static HTML in `docs/` (`index.html` + `assets/site.css`), no Jekyll and no
build step; `docs/.nojekyll` keeps Pages from running Jekyll over the markdown files. Deployment
is `.github/workflows/pages.yml` on every push to `main` that touches `docs/**`: it fails if
`docs/index.html` or `docs/assets/site.css` is missing, then uploads `docs/` as the Pages
artifact via `actions/configure-pages` + `actions/upload-pages-artifact` + `actions/deploy-pages`
with `pages: write`/`id-token: write`/`actions: read` and the `github-pages` environment.
`actions: read` is not optional: the explicit `permissions` block replaces the token defaults, and
`deploy-pages` resolves the `github-pages` artifact through the Actions API — without it the step
fails with `Fetching artifact metadata failed` and then `No artifacts named "github-pages" were
found` even though the artifact exists in the run.

One repository setting is not code: **Settings → Pages → Build and deployment → Source must be
`GitHub Actions`**. With `Deploy from a branch` the workflow run fails at the deploy step. Pages
must also be enabled once for the `github-pages` environment to exist; enabling it is a single
API call, and `configure-pages` fails with `Get Pages site failed … HTTP 404` until it is done:

```sh
gh api -X POST repos/pijalu/gittorent/pages -f build_type=workflow
gh api repos/pijalu/gittorent/pages   # confirms "build_type":"workflow"
```

`GITHUB_TOKEN` cannot do this (`enablement: true` needs admin rights), so it stays a maintainer
action. The site then serves
`docs/` at `https://pijalu.github.io/gittorent/`; links to the markdown sources point at
`github.com/pijalu/gittorent/blob/main/docs/...` because Pages would serve `.md` files as raw
text.

Every code block on the site is a transcript of a real run — update the HTML when a command's
output changes, and keep `docs/seeding.md` (the canonical publisher guide) in sync with it.

## Testing rules

- Tests that claim Git/torrent compatibility must run the real `git` binary and real loopback torrent transfers. No mocks of Git, no fake object stores.
- Network determinism: loopback only, `NoDHT`, trackers/PEX/uTP disabled, explicit peers. DHT tests are separate, explicitly skipped when the environment cannot support them (`t.Skip` with a reason — never a silent pass).
- Every security finding in spec §7 gets a test: secret exclusion, rollback/equal-sequence conflict, forged/altered signature, torrent path traversal, symlink rejection, corrupt pack, oversized metainfo, unsupported inputs.
- Never weaken, skip, or hard-code a test to make it pass. A passing test that does not exercise the bug is not verification.
- Prefer table-driven unit tests for pure logic (snapshot canonicalization, ref selection, validation) and one honest end-to-end test per user-visible capability.

## License

- `got` is **GPL-3.0-or-later**. `LICENSE` at the repo root is the verbatim GNU GPL v3 text from `https://www.gnu.org/licenses/gpl-3.0.txt`; never edit it, never retype it.
- Every new `.go` file outside `research/` starts with:

  ```go
  // Copyright (C) 2026 Pierre Poissinger
  // SPDX-License-Identifier: GPL-3.0-or-later
  ```

  `make license` (part of `make check`) fails without it. `research/` is exempt as provenance, but is still covered by the project license.
- Adding, removing or bumping a dependency requires updating [`docs/licensing.md`](docs/licensing.md) in the same commit: the audit lists every compiled module with its license and records the GPLv3 compatibility argument.
- Allowed dependency licenses: MIT, ISC, BSD-2-Clause, BSD-3-Clause, Apache-2.0, MPL-2.0, public domain/Zlib. Refuse GPL-2.0-only, AGPL, SSPL, Commons-Clause, source-available or proprietary terms — they cannot be combined with GPLv3.
- Contributions are accepted under `GPL-3.0-or-later`; no CLA, no copyright assignment.

## Code conventions

- Errors: wrap with `fmt.Errorf("...: %w", err)`, lowercase, no trailing punctuation. User-facing failures include the next action.
- No global mutable state; pass `context.Context` and an explicit logger/callback for progress output. The single exception is `internal/version.stamped`, which the linker must be able to assign (`-X .../internal/version.stamped=...`); nothing else writes it.
- Complexity budget, enforced by `make lint`: `gocyclo` ≤ 12, `gocognit` ≤ 15. Applies to tests too — split a large test into helpers rather than lowering the gate.
- File-size budget, enforced by `make loc`: 500 lines per file is the target, 1000 is the hard cap. When a file grows past the target, split by responsibility, not by line count.
- SOLID, concretely here: one responsibility per file/package (`gitx` runs git, `snapshot` owns the schema, `publish`/`fetch` orchestrate only); interfaces are declared by the consumer that needs them (`pointer.Resolver`, `fetch.Source`), not by the implementation; dependency direction is `cmd` → `internal/{helper,publish,fetch}` → shared packages, and no package imports `cmd`; extension happens by adding an implementation of an existing interface, never by adding a type switch on concrete packages; no package reaches into another package's storage layout.
- **Any defect found must be fixed**, not documented away and not left as a TODO. If a fix is genuinely out of scope, stop and report it with the evidence.
- All filesystem writes: `os.OpenFile` with `0600`/`0700` for keys, atomic rename for state files.
- Never log private keys or full descriptors containing peer addresses at info level.

## Repository hygiene

- `research/` holds feasibility evidence (`sources/`, `poc/`, `work/`). `research/sources/` and `research/poc/work|bin/` are **git-ignored** (92 MB / large binaries). `research/poc/*.go` + `go.mod` are tracked as provenance; do not "fix up" the PoC — it is a snapshot of a completed experiment.
- Commits: imperative subject ≤ 72 chars, body explains *why*, one logical change per commit. Reference `docs/plan.md` milestone (e.g. `M3`) when implementing planned work.
- Update `docs/plan.md` when a normative decision changes (schema, verification order, layout). Spec (`docs/feasibility.md`) is research output — do not rewrite it; supersede it in the plan.
