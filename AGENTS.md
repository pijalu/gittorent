# AGENTS.md

Project: **`got` — Git Over Torrent**. Signed, immutable snapshot distribution for public read-only Git repositories.
Read before changing anything: [`docs/feasibility.md`](docs/feasibility.md) (evidence-backed spec) and [`docs/plan.md`](docs/plan.md) (normative decisions, milestones, contracts).

## Ground rules

- **Git is optional; two engines, one contract (plan.md §3.4).** `got` is an all-in-one Git
  client: `init`, `add`/`commit`/`status`/`log`/`diff`/`show`/branch/`checkout`/`swap`/`tag`/`merge`/
  `rebase`/`remote`, plus `publish`, `resolve` and `clone`, all work on a machine with **no `git` binary on
  `PATH`**. Both engines implement the `gitops.Ops` contract (`internal/gitops`), so nothing above
  them branches on which one it got. `internal/gitx` runs canonical Git as a subprocess and stays
  the **authoritative, accelerated path** whenever it is usable: it is the reference
  implementation, what interop tests judge with, and what produced the bytes existing publications
  were named after. `internal/gitlocal` implements the same operations on `go-git` (pack assembly,
  pack indexing, ref reconciliation, integrity checking) and is used when git is absent or older
  than `MinVersion`. Never reimplement pack/object semantics outside these two engines. The
  contract is enforced by `TestGoGitStaysBehindTheBoundary`
  (`internal/gitlocal/boundary_test.go`, run by `make check`) plus the compile-time
  `var _ gitops.Ops` assertions, not by memory.
- **Canonical Git owns Git *semantics*; it does not own the *requirement*.** This replaces the
  earlier ground rule "canonical git owns Git semantics, so `got` shells out for anything whose
  bytes are published". The trust anchor never depended on the publisher owning a git binary: the
  snapshot signs the digests of the chunks that were actually produced, and the consumer checks
  signature → digest → rebuilt refs regardless of who packed them. What canonical git still owns
  is the *reference* answer, and one operation it alone can perform: `upload-pack`, i.e. serving
  `git clone got://…` to a canonical client (that client is git, so it is not a got dependency).
  Byte-identity caveat: pack bytes are deterministic per engine, not across engines, so two
  publishers of the same objects on different engines derive different chunk names. Both
  publications are valid and self-verifying; a fork still seeds the chunks its upstream published
  only when it packs with the same engine.
- **Interop with canonical Git is a requirement, not a side effect.** A repository `got` writes
  through `internal/gitlocal` must be usable by canonical `git` without repair, and a repository
  canonical `git` writes — including a bare mirror materialised from verified chunks — must be
  readable through it. Every operation added to the backend needs a test in both directions
  (`git fsck --strict` clean outbound, `git rev-parse`/`git log` agreement inbound) in
  `internal/gitlocal/porcelain_test.go`, and any go-git compatibility gap that breaks a direction is
  a defect to fix or gate, not a footnote. The current set — `init` (with `--branch`/`--bare`),
  `add`, `status`, `commit` (with `--amend`), `log`, `diff` (worktree, `--cached`, revisions),
  `show`, branch/`checkout`/`switch`, `merge` (fast-forward when possible, otherwise a three-way
  merge commit — file-level granularity, conflicts and unrelated histories refused), `rebase`
  (replay the branch's own commits onto an upstream tip, authors kept, already-applied commits
  skipped), tag, remote, and `clone` of a
  local path — is reachable as `got init/add/status/commit/log/diff/show/branch/checkout/switch/
  tag/merge/rebase/remote` (`cmd/got/local.go`), each with its own help topic (`cmd/got/help.go`), and a
  round-trip `git clone`
  of a backend-built repository plus a published-and-cloned go-git-authored one
  (`internal/gitlocal/roundtrip_test.go`, `internal/fetch/gogit_author_test.go`) are part of the gate.
- **Never publish a live `.git` directory.** Only content-addressed chunk packs built from an explicit ref allowlist (`refs/heads/*`, `refs/tags/*`), into a staging dir.
- **Immutability first.** Artifacts are immutable content-addressed chunk packs (one self-contained Git pack per torrent, named after the SHA-256 of its bytes) and the signed snapshot is published as its own immutable torrent; the only mutable thing is the pointer. Freshness is `sequence`, never timestamps.
- **Reuse is a requirement, not an optimisation.** A chunk's name is its content address, so two repositories holding the same objects must derive the same torrent info-hash. Never let local state (pack layout, compression config, ordering) leak into published chunk bytes; a fork must seed the packs it shares with its upstream (plan.md §3.2d).
- **Verify before use, in this order:** repository/format + ML-DSA-87 key commitment → signature → sequence monotonicity → per-chunk info-hash + sha256/size → pack indexing per chunk + repository integrity check → applied refs equal the signed refs map. With git on `PATH` that is `git index-pack` + `git fsck --strict --no-dangling`; without it, `internal/gitlocal`'s `IndexPack` (self-contained pack only) and `Fsck` (every reachable object re-hashed, refs must resolve). Same order, same refusals either way.
  - **One repository-authentication protocol.** Snapshot format 1, `got1` identities and `gotp1:` links require ML-DSA-87. Ed25519 is exclusively for BEP-44 discovery. There is no Ed25519 verification fallback, migration command or legacy environment opt-in.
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
cmd/got/                CLI: init, publish/serve/seed, clone, resolve, pull, cache, version, help,
                        and the local Git vocabulary: add/status/commit/log/diff/show/branch/
                        checkout/switch/tag/merge/rebase/remote — every command with its own help topic
cmd/git-remote-got/     Git remote helper (capabilities, option, connect git-upload-pack)
internal/gitops/        the engine contract: Repo/RefSet/LoggedCommit types + Ops interface, no
                        implementation, imported by both engines and by the pipeline above them
internal/gitengine/     engine selection: canonical git when present and new enough, else go-git
internal/gitx/          canonical git exec wrappers (rev-parse, refs, pack-objects, index-pack,
                        fsck, upload-pack) — the authoritative/accelerated engine
internal/gitlocal/      go-git engine: the local repository vocabulary (discovery with
                        SHA-256/alternates/shallow refusal, init, status, log, add/commit (amend),
                        diff, show, branch/checkout/switch, merge (three-way merge commit when a
                        fast-forward is impossible; conflicts refused), rebase (replay onto an
                        upstream tip), tag, remote, local clone, identity) and the same Ops
                        pack/index/refs/fsck operations, used when
                        git is absent; no wire protocol (upload-pack stays canonical)
internal/identity/      ML-DSA-87 authentication + Ed25519 BEP-44 discovery keys; got1 IDs
internal/refs/          ref name + OID validation under the publication allowlist (syntactic;
                        canonical git check-ref-format stays the authority)
internal/snapshot/      snapshot v1 schema, canonical bytes, ML-DSA-87 sign/verify only
internal/chunk/         content-addressed chunk plan, pack bytes, publish-side verification
internal/artifact/      staging, sha256, v1 torrent metainfo creation, VerifyData (piece hashes)
internal/torrentx/      anacrolix/torrent client config: hybrid peer (download + serve),
                        seeder, BEP-9 metadata exchange
internal/swarm/         swarm policy: peer-set merge/cap/validation, announce loop
                        (cadence + deregistration); consumed by fetch/publish/seed
internal/seed/          serve and announce everything a client cache holds (`got seed`)
internal/pointer/       the pointer Resolver interface and the pointer file form (a local path
                        or file: URL); http(s) locators are refused loudly by the router
internal/magnet/        magnet v1 link parse/encode + BEP-9 resolver (fetch.Source)
internal/packed/        the gotp1: packed link — a publication in ~160 characters
                        (parse/render/canonicalise, fetch.Source over its peer hints)
internal/dhtx/          BEP-44 signed items + the DHT resolver for a bare repository ID
                        (cancellation propagates, availability falls back to re-verified cache)
internal/source/        locator routing: one string, one resolver — pointer file, magnet, packed
                        link, torrent file, repository ID, follow; the disk wins over got1 prefix routing
internal/torrentfile/   the .torrent document form: a publication handed over as a file
                        (read, validate, render as its magnet link)
internal/mirror/        the bare Git mirror a verified snapshot is applied to: index-pack per
                        chunk, ref reconciliation, integrity check, atomic swap into the cache
internal/cache/         cache description + prune: retention, dry-run, the cache's exclusive lock
internal/state/         publisher state (<git-dir>/got) + client cache state
internal/fsx/           small filesystem helpers shared by got packages
internal/logx/          how much of the torrent libraries' own logging reaches the terminal
internal/version/       build version (linker stamp → module version → devel)
internal/publish/       plan → chunk → verify → metainfo → sign → seed → pointer
internal/fetch/         resolve → verify → download chunks → apply (mirror) → upload-pack;
                        owns the cache-root advisory lock (shared for fetch/seed, exclusive for prune)
internal/helper/        remote-helper protocol loop
internal/gittest/       test helpers driving real canonical git (test-only)
internal/testtracker/   test-only BEP-3 tracker + torrent rewriter, for client-interop proofs
internal/testigd/       test-only UPnP Internet Gateway Device, for NAT-mapping proofs
internal/e2e/           end-to-end suites (`go test -tags e2e`): real git, loopback torrents,
                        private DHT (`make e2e`)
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
make check       # vet + lint + license + tests + cross (must be green before commit)
make cross       # cross-compile darwin/linux/windows on amd64+arm64, then vet windows (tests too)
make e2e         # end-to-end clone/fetch/pull tests against real git (loopback torrents),
                 # including the ID-only multi-seeder clone over a private DHT
```

Requires: `go` ≥ 1.27 and `git` ≥ 2.40 on `PATH` **for the test suite and the interop gate**, not for
`got` itself: the binary runs every base feature with no git installed. `make tools` once per toolchain bump;
`make lint` (and therefore `make check`) fails with `run 'make tools'` if the pinned binaries
are absent.

**Every target must keep compiling.** The product targets macOS, Linux and Windows on amd64+arm64
([`docs/platforms.md`](docs/platforms.md)); `make check` runs `make cross`, which fails on a POSIX-only
syscall, an untagged `golang.org/x/sys/unix` import or a Windows-hostile test file. Platform-specific
code goes in `_unix.go` / `_windows.go` files behind `//go:build` tags — never a `runtime.GOOS` switch
around a syscall — and the shared half stays in the untagged file. A test that needs a unix-only
facility lives in a `_unix_test.go` file or skips with `t.Skipf` naming the platform reason. Execution
on Windows is gated by the `windows-latest` CI job, not by the unix gate, which can only compile it.

**Run the slow gates locally, keep CI fast.** `make check` and `make e2e` run locally before
push — CI exists to confirm on the platforms a developer does not have (a real Windows kernel,
a privileged Linux network namespace), not to discover what a local run would have caught.
Do not park a session watching CI poll; push after the local gates are green and continue with
the next task, reading the results when they land. A job that only reproduces a local run is
wasted minutes: if a workflow step duplicates something `make check`/`make e2e` already proves
locally, make it cheap (caches, native-only steps) or drop it.

**Close what you open.** A torrent peer keeps the cache's piece-completion database open, and
Windows will not delete an open file, so a leaked peer surfaces as a sharing violation in an
unrelated `t.TempDir` cleanup rather than as the leak it is. `fetch.Result.Close` releases the peer a
fetch leaves serving and `fetch.CloseSource` releases a discovery-backed resolver's peer and socket;
every caller that owns one closes it. Long-running commands (`got serve`, `got seed`) are the
deliberate exception: they hold their peer for as long as they run.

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
   and `macos-latest` plus a native `windows-latest` gate (build, vet, unit tests), cross-builds
   `got`/`git-remote-got` for linux, darwin and windows on amd64 and arm64 with the tag stamped in,
   publishes `got-vX.Y.Z-<os>-<arch>.tar.gz` (`.zip` with `.exe` binaries for windows) plus a
   `SHA256SUMS` file, and creates the GitHub release with generated notes. A red gate publishes
   nothing.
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
`docs/concepts.md` is the deep dive: the site and the README stay high level and link to it rather
than explaining chunks, snapshots and the verification order themselves. Console blocks are the
only artifact of record — there is no screenshot, because a picture of a terminal goes stale as
soon as the output changes and no test can check it.

## Agent skill

`skills/got/SKILL.md` is a ready-made agent skill (YAML frontmatter + instructions) so an agent can
drive `got` without rediscovering the flags and the failure modes. It is user-facing documentation,
not part of the binary: update it in the same commit as any change to a command's flags, output
fields, or error strings.

## Documentation rules

Docs are part of the product: the README and the site are the first thing a reader sees, and the
agent skill is how an agent learns the tool. These rules exist because each one was broken once
and cost a reader time.

- **Write for two audiences, in that order.** README and site answer "what is this and can it do my
  job"; `docs/concepts.md`, `docs/seeding.md` and `docs/git.md` answer "how, exactly". The high-level
  page links to the deep dive rather than half-explaining it.
- **Locality of information.** Never send a reader somewhere else for a fact they need *now*. State
  it inline when it fits in a sentence ("the sequence must go up, so rollback is refused"), and
  link out only for depth. A bare `§9.10` or "see plan.md" in the middle of a procedure is a bug.
- **No internal shorthand in user-facing docs.** Milestone codes (`M7`, `M13`) and plan section
  numbers are internal bookkeeping: they live in `docs/plan.md` and in commit messages, never in
  README, the site, `concepts.md`, `seeding.md`, `git.md`, `platforms.md`, `decentralization.md` or
  the agent skill. Say what is true instead ("shipped") or name the behaviour.
- **Separate the command from the output.** A console block starts with `$ ` before what the user
types; output lines have no prompt. Multi-step flows show the command, then its output, then one
  line of interpretation — never a merged blob. Mark the parts that matter (a field name, a result)
  the way the surrounding page does.
- **Every console block is a real run.** Copy it from a terminal; never compose the output you expect.
  When output changes, update every block that quotes it in the same commit (README, site, seeding,
  `git.md`, skill). If a block cannot be reproduced, delete it rather than leaving it wrong.
- **Every command leaves a usable repository with no `git` installed.** Documented flows must work
  on a machine without `git`: if a step needs git, say so and give the `got` equivalent. A command
  that leaves a half-built or unreadable repository is a defect, not a caveat.
- **State limits plainly, with the remedy.** "Not proven: NAT traversal across carrier-grade NATs"
  is useful; "limited support" is not. Each limit gets the command or flag that works around it.

## Working a defect or a gap

Every defect, regression or missing capability is tracked in a GitHub issue — including one you
find yourself. The loop is fixed, and skipping a step is how a fix ships without a reason:

1. **Log it.** `gh issue create` with: what happens (the command and its real output), why it
   matters, and where the relevant code lives. A reproduction in the body beats a description of
   one.
2. **Review.** Read the code that produces the behaviour before deciding anything. The issue body
   lists options; the fix chooses one and says why in the commit.
3. **Plan.** Say what changes, what does not, and how it will be verified — which test fails now.
4. **Fix.** Smallest change that addresses the issue. A second defect found on the way is its own
   issue, not a silent bundle.
5. **Test against the original reproduction**, not only against a new test that happens to pass. The
   new test is added too, and it must fail before the fix.
6. **Commit referencing the issue** (`Fixes #N` / `Refs #N`), run the full gate, push.
7. **Close the issue** with the commit hash and what was verified: `gh issue close N -c "…"`.

If a defect cannot be fixed in scope it stays open with the evidence that blocked it. Never
document a defect away, and never leave a TODO where an issue belongs.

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
- Commits: imperative subject ≤ 72 chars, body explains *why*, one logical change per commit.
  Reference the `docs/plan.md` milestone (e.g. `M3`) in the *commit message* when implementing
  planned work; milestone codes never appear in user-facing docs (see Documentation rules).
- Update `docs/plan.md` when a normative decision changes (schema, verification order, layout). Spec (`docs/feasibility.md`) is research output — do not rewrite it; supersede it in the plan.
