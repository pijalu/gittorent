<p><img src="assets/raven.svg" width="96" height="84" alt="got raven messenger logo"></p>

# `got` — Git Over Torrent

**Your repository, without a server.** `got` publishes a Git repository once and lets everyone
clone it from each other over BitTorrent instead of from one host. What a consumer downloads is
not trusted because of where it came from: the publisher signs a snapshot with ML-DSA-87, and
every clone verifies that signature, the chunk checksums and a full Git integrity check before a
single object reaches your working copy.

You get a mirror that keeps working when the origin, the DNS name or the hosting provider does
not — as long as someone, anywhere, still seeds.

- **Read-only swarm, keyed writes.** Anonymous peers can only read. A push publishes through the
  daemon that holds the repository's signing key (`got push`, or `git push` to a `got::` remote) —
  the same torrents, the same signatures, no server, no forge.
- **Public by design.** Torrents carry no access control and expose peer addresses. Publish
  public repositories only.
- **No server in the path.** No index, account, official seeder, or tracker is required. Public
  trackers are on by default, refreshed daily with cached and embedded fallbacks; use `--tracker`
  or `--tracker-list` for a specific set, and `--no-tracker` to opt out without disabling DHT.

Project site: <https://pijalu.github.io/got/>

## Quick start

Choose the [focused quickstart](docs/quickstart.md) for your starting point. All ordinary commands
below run in the current checkout; got discovers it just as Git does. Publish **public content only**.

### Publisher quickstart

Starting a new project needs `got`, but not a `git` executable:

```sh
mkdir demo
cd demo
got init
printf '# My public project\n' > README.md
got add README.md
got commit -m "first commit"
got publish
```

<!-- GOT_TERMINAL:publisher-publish -->
<div class="terminal" data-terminal-id="publisher-publish" data-expected-status="0"><div class="terminal-meta"><span><strong>Publish and share sequence 1 (loopback recording)</strong> · <code>publisher-publish</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-publish">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-publish"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got publish --listen 127.0.0.1:0 --offline --no-tracker</span></span>
<span class="terminal-line terminal-output">share gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
<span class="terminal-line terminal-output">repository got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7</span>
<span class="terminal-line terminal-output">sequence 1</span>
<span class="terminal-line terminal-output">chunks 1 (new 1, already staged 0)</span>
<span class="terminal-line terminal-output">infohash c6e0d087f1f56fee11cb18a7cb95622d0d628dce</span>
<span class="terminal-line terminal-output">magnet magnet:?xt=urn:btih:c6e0d087f1f56fee11cb18a7cb95622d0d628dce&amp;dn=got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7.1.snapshot.json&amp;xl=10436&amp;x.pe=127.0.0.1:59651</span>
<span class="terminal-line terminal-output">pointer /work/publisher/.git/got/pointer.json</span>
<span class="terminal-line terminal-output">seeders [127.0.0.1:59651]</span>
<span class="terminal-line terminal-output">serving; press ctrl-c to stop</span>
<span class="terminal-line terminal-output">to let someone else clone this repository, send them the line above starting with &#34;share&#34;</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

Commits use `user.name` and `user.email` from environment, repository-local, or global Git config.
`got init --user` and `got commit --author` are optional overrides, not setup requirements.

Leave `got publish` running while the first consumer clones. It signs sequence 1, writes
`.git/got/pointer.json`, prints a **`share gotp1:`** line, and seeds in the foreground. Ctrl-C hands
availability to the automatically started daemon. Send the complete share line to a new consumer;
they copy only the untruncated `gotp1:` token. Never share `.git/got/keys/` or daemon credentials.

For an existing checkout, got adds publication state without replacing Git history, refs, remotes,
config, or the worktree:

```sh
cd existing-checkout
got init
printf '\nPublic release notes.\n' >> README.md
git add .
git commit -m "prepare public release"
got publish
```

See [Create a new repository](docs/quickstart/new-repository.md) or
[Publish an existing Git repository](docs/quickstart/existing-git.md) for the focused procedures.

### Consumer quickstart

Copy the `gotp1:` token from the publisher's complete share line. As with Git, the destination is
optional; got infers the canonical `got1` repository-ID directory and prints it:

```sh
got clone 'gotp1:…'
cd got1… # use the full directory printed by clone
got remote
got pull
```

<!-- GOT_TERMINAL:consumer-clone -->
<div class="terminal" data-terminal-id="consumer-clone" data-expected-status="0"><div class="terminal-meta"><span><strong>Clone the exact shared token with an inferred destination</strong> · <code>consumer-clone</code> · consumer root</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for consumer-clone">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal consumer-clone"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got clone --offline --no-tracker gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span></span>
<span class="terminal-line terminal-output">Cloning into &#39;got1ml7ypvsdozmnivsvv2r67ehqqcqkcanmppi66yf6hwxyefg7haktsk27wti6p2quuukwqrotjlasotete3w7nj63tta7kxyc5iardm3pmlbkege653cjja3avuk3deu7&#39;...</span>
<span class="terminal-line terminal-output">remote origin got::follow:gotp1:AWL_h9ZDdljUVlWuo--Q8ICgoQGse9HvYL49r4IU3zgVOStftNHn6hSlFWhF00rBJ0yTJu32p9ucwfVfAuoBEbNvYsKiGJ7uxJSDYK0VsZKfAcbg0Ifx9W_uEcsYp8uVYi0NYo3OAQR_AAAB6QM</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

The first checkout is the pinned signed publication. Its `follow:` origin lets later pulls discover
newer sequences and fall back to the pin. A consumer receives no publisher private key and cannot
push over that identity.

After local commits, a divergent pull records the new origin tip without discarding work. Run
`got rebase`, or `got pull --merge` to retain both histories. Monitor availability with
`got daemon status`, `got daemon statistics`, `got daemon jobs list`, and `got cache info`.
`got seed` explicitly serves the whole verified cache; Ctrl-C hands it to the daemon. See
[Clone and update](docs/quickstart/consumer.md) and [Troubleshooting](docs/troubleshooting.md).

### Push, recovery, and advanced controls

`got push origin main` is an optional keyed-publisher workflow, not a requirement for publication.
It needs Git 2.40+ on the client and daemon host and the writable publisher daemon holding the key.
Follow the [authenticated push guide](docs/quickstart/push.md). A consumer without that key receives
a read-only refusal; running `got init` there creates a separate fork identity.

Run `got serve` in the publisher checkout to re-seed recorded publications without minting a new
sequence. `got daemon stop` deliberately stops daemon seeding. Explicit repository, pointer,
listener, discovery, tracker, and daemon overrides belong to the
[publishing guide](docs/seeding.md) and [command reference](docs/reference.md), not the ordinary path.

## Diagnostics and verbosity

Successful commands stay quiet apart from their normal results. Add `-v` before any command for
connection, transfer, and daemon-start activity; `-vv` adds endpoints, readiness, PIDs, and snapshot
metadata; `-vvv` adds trace detail. `--verbose` is repeatable and equivalent to `-v`:

```sh
got -v daemon start
got -vv daemon status
got -vvv clone 'gotp1:…'
```

Detached daemons and Git helpers inherit the selected level. Diagnostics go to stderr and must not
contain passwords, authorization headers, Basic credentials, or private keys. `GOT_DEBUG=1` remains
available for library debug logging when no explicit level is selected. See the
[diagnostic reference](docs/reference.md#diagnostic-verbosity) and
[troubleshooting guide](docs/troubleshooting.md).

## Five things worth knowing

1. **A key commitment is the identity.** `got init` creates an ML-DSA-87 authentication key and a
   separate Ed25519 BEP-44 discovery key (one 132-character `got1…` name per repository). Lose the
   key pair and consumers treat the project as a different repository; never commit it. Snapshot
   format 1 always requires ML-DSA-87; there is no legacy repository-authentication mode.
2. **Content, not copies.** A publication is split into Git pack **chunks** named after the
   SHA-256 of their bytes, so identical objects are always the same torrent. A fork republishes
   only the chunks it added, and a peer holding only the upstream's chunks helps its clone.
3. **Freshness is a number.** Each publication signs a snapshot with a `sequence`. Rollback and
   equal-sequence conflicts are refused — timestamps never decide anything.
4. **Five ways to share, and one of them fits in a chat message.** A packed link (`gotp1:…`,
   ~160 characters) carries the repository identity, the publication and a peer; a pointer file
   (a path), a magnet link (self-contained address of the signed snapshot) and a `.torrent` file
   (the conventional BitTorrent document, with your addresses in it) all work too, and a
   repository name is resolved through the DHT. All of them are hints: the signature decides what
   is accepted.
5. **Git is optional.** `got` is an all-in-one client: `init`, `add`, `commit`, `log`, `diff`,
   `branch`, `merge`, `rebase`, `tag`, `publish`, `clone`, `pull`, `daemon` work with **no `git`
   binary on `PATH`**. When git is installed, `got` uses it as the authoritative engine. The one
   flow that needs git on both ends is a push: `got push` drives canonical `git push` on the
   client, and the receiving daemon runs git's receive-pack.

## Install

Requires **Go ≥ 1.27** (for ML-DSA-87 signing and TLS) and **macOS 13+** on Apple platforms
(and **git ≥ 2.40** for the test suite and for `git clone got://…`; the `got` binary itself needs
no git).

```sh
go install github.com/pijalu/got/cmd/got@latest
go install github.com/pijalu/got/cmd/git-remote-got@latest
```

Both binaries are needed: `got clone` drives `git-remote-got`, which must sit next to `got` or on
`PATH`. From a checkout use `make build` (`./bin/`) or `make install`. Prebuilt archives for
macOS, Linux and Windows on amd64/arm64 with `SHA256SUMS` are attached to every release.

<!-- GOT_TERMINAL:publisher-version -->
<div class="terminal" data-terminal-id="publisher-version" data-expected-status="0"><div class="terminal-meta"><span><strong>Print the got version</strong> · <code>publisher-version</code> · publisher</span><button class="terminal-copy" type="button" data-terminal-copy aria-label="Copy command for publisher-version">Copy command</button></div><pre class="terminal-screen" tabindex="0" aria-label="Recorded terminal publisher-version"><code><span class="terminal-line terminal-command"><span class="terminal-prompt" aria-hidden="true">jon@thewall:~$</span> <span class="terminal-command-text">got version</span></span>
<span class="terminal-line terminal-output">got v0.1.2-168-gbdbc868-dirty</span>
</code></pre><p class="terminal-status">Expected and actual exit status: 0; <span class="terminal-copy-status" aria-live="polite"></span></p></div>
<!-- /GOT_TERMINAL -->

## Everyday commands

| you want to… | command |
| --- | --- |
| start a repository (and its signing key pair) | `got init` (uses your Git identity; `--user` is an optional local override) |
| work as usual | `got add .` · `got commit -m "msg"` · `got status` · `got log --oneline` · `got diff` |
| branch, merge, tag, remotes | `got branch topic` · `got checkout topic` · `got merge topic` · `got tag -m "release" v1` · `got remote add origin URL` |
| publish a snapshot and seed it | `got publish` |
| hand the publication over as a file | `got publish --pointer pointer.json --torrent repo.torrent` |
| re-seed every recorded publication | `got serve` |
| serve everything this cache holds | `got seed` |
| keep seeding after ctrl-c | the daemon does it — check with `got daemon status` · `got daemon statistics`, stop with `got daemon stop`, run one explicitly with `got daemon start` |
| push a commit into the swarm | `got push origin main` (drives `git push`; the publisher's daemon holds the key) |
| share it with someone | send them the `share gotp1:…` line `got publish` prints |
| clone from a link, a pointer, a torrent file or a name | `got clone gotp1:…` · `got clone --pointer p.json` · `got clone 'magnet:?xt=…'` · `got clone --torrent repo.torrent` · `got clone --id got1…` (append a directory to override the inferred `got1` destination) |
| update a clone | `got pull` (in the clone; add `--merge` when it diverged, or `got rebase`) · `git pull` when git is installed |
| check what a locator would give you | `got resolve --pointer p.json` · `got resolve --packed gotp1:…` · `got resolve --torrent repo.torrent` |
| see what the cache holds, and bound it | `got cache info` · `got cache prune --keep 2` (add `--dry-run` first) |
| read the manual | `got help`, `got help commit` |

Notes that save an afternoon: flags are Go-style, so it is `got commit -a -m "msg"`, never
`-am`; `got merge` fast-forwards when it can, otherwise it makes a merge commit (whole files only
— a path changed on both sides is refused); there is no `reset`, `stash` or
`cherry-pick`; and running any command from a subdirectory applies it to the
repository that contains it, as git does.

## Where to go next

The README stops at "it works, here is how to drive it". Everything else has its own document:

| You want to… | Read |
| --- | --- |
| understand how it works before trusting it | [`docs/concepts.md`](docs/concepts.md) — snapshots, chunks, cache layout, verification order, security model |
| publish, re-seed, share and troubleshoot | [`docs/seeding.md`](docs/seeding.md) — the publisher guide, every command and error |
| keep a seed alive after you close the terminal | [`docs/seeding.md`](docs/seeding.md) — the daemon, its registry and jobs, remote daemons, authenticated push (design in [`docs/plan/daemon.md`](docs/plan/daemon.md)) |
| use the protocol with plain `git` | [`docs/git.md`](docs/git.md) — `git-remote-got`, `got::` URLs, `git clone/fetch/pull`, pushing through the daemon, env vars |
| know why there is no server and what that costs | [`docs/decentralization.md`](docs/decentralization.md) — identity, discovery, threat model, offline behaviour |
| run it on macOS, Linux or Windows | [`docs/platforms.md`](docs/platforms.md) — per-target test status and platform-specific code |
| judge whether it is ready for work you depend on | [`docs/production-readiness.md`](docs/production-readiness.md) — the observed gaps, ranked, each with an issue |
| drive `got` from an AI agent | [`skills/got/SKILL.md`](skills/got/SKILL.md) — a ready-made agent skill |
| change the code | [`AGENTS.md`](AGENTS.md) + [`docs/plan.md`](docs/plan.md) — ground rules and normative decisions |
| check the dependency licenses | [`docs/licensing.md`](docs/licensing.md) — audit of every compiled module |

## Status and limits

Early (`v0.1.2`) but honest: the whole vertical slice is implemented and tested end to end
against real `git`. These limits are deliberate scope, not bugs:

- **Read-only swarm; writes are keyed, not anonymous.** Peers without the signing key can only
  read. `got push`/`git push` into a `got::` remote publishes the next sequence through the daemon
  that holds the key (canonical git required on both ends); with no daemon, it refuses with an
  explicit error.
- **SHA-1 repositories only.** SHA-256 repositories are refused at init and at publish.
- **Networking works, and the proof has widened.** `got` listens on every interface by default,
  advertises a routable address (a bound host, the host's outbound address, or the router's
  external address over UPnP) and discovers peers through the DHT. Four things are now measured
  rather than asserted: a clone that crosses a real NAT through a forwarded port (`make e2e-nat`),
  a publisher behind a NAT becoming reachable through its own UPnP mapping with the consumer
  holding nothing but a share string (same target), a mainstream third-party BitTorrent client
  fetching a publication byte for byte (`make e2e-interop`), and three seeders serving two dozen
  concurrent consumers without exceeding their peer cap. What is still **not proven**: real
  internet scale, carrier-grade or symmetric NATs, and clients that speak only magnet/DHT. See
  [`docs/platforms.md`](docs/platforms.md) for the transcripts and the exact boundary.
- **Nothing is private.** Publishing exposes peer addresses; there is no access control.
- **Refused loudly, never half-published:** shallow or partial repositories, alternates, symlinks
  inside artifacts, LFS payloads, oversized metainfo.

[`docs/production-readiness.md`](docs/production-readiness.md) lists the gaps that stand between this
and software you rely on for work — cache growth, no resource limits on a seeder, the cost of an
update — each ranked and tracked as an issue.

## Platform support

`got` and `git-remote-got` build and run on **macOS 13+, Linux and Windows** (amd64 + arm64); `make
check` cross-compiles all six targets and the Windows job runs natively in CI. Details, including
the two behaviours behind build tags and the per-target test matrix:
[`docs/platforms.md`](docs/platforms.md).

## Contributing

Read [`AGENTS.md`](AGENTS.md) first, then:

```sh
make tools    # pinned lint toolchain
make check    # vet + lint + license + unit tests + cross-build + site validation
make e2e      # clone/fetch/pull against real git over torrent
make site     # render every document and crawl the local GitHub Pages artifact
```

Both must be green before a commit is proposed; CI runs exactly those commands on
`ubuntu-latest`, `macos-latest` and `windows-latest`. Complexity and file size are enforced, every
Go file needs an SPDX header, and dependency changes require updating
[`docs/licensing.md`](docs/licensing.md) in the same commit.

## License

Copyright (C) 2026 Pierre Poissinger. `got` is free software under the
**GNU General Public License, version 3 or later** (`GPL-3.0-or-later`) — see [`LICENSE`](LICENSE)
and the dependency audit in [`docs/licensing.md`](docs/licensing.md). Distributed in the hope that
it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY
or FITNESS FOR A PARTICULAR PURPOSE.
