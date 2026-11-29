# Using got with `git`

`got` publishes a Git repository as signed snapshots over BitTorrent. You do not have to use `got`'s
own commands to consume one: `git-remote-got` is a standard Git remote helper, so ordinary
`git clone`, `git fetch`, `git pull` and `git ls-remote` work against a publication — as long as
`git` ≥ 2.40 and the helper binary are installed.

This page is about that integration. For publishing, sharing and the protocol itself, read
[`seeding.md`](seeding.md) and [`concepts.md`](concepts.md).

## Install the two binaries

```console
$ go install github.com/pijalu/gittorent/cmd/got@latest
$ go install github.com/pijalu/gittorent/cmd/git-remote-got@latest
```

Git finds a remote helper by name: a URL starting with `got::` is handled by a program called
`git-remote-got`. `got clone` looks next to itself first, then on `PATH`; plain `git clone` only
looks on `PATH`, so both binaries must be installed (or `./bin` must be on `PATH` after
`make build`).

```console
$ git --version
git version 2.50.1
```

The helper has no `--version` flag of its own: it speaks the remote-helper protocol on stdin and
reports version drift only through the errors it shares with `got`. Both binaries come from the
same build, so install them together — mixing versions is how a helper starts disagreeing with the
CLI about locators.

## URLs

A `got::` URL is the locator you would otherwise pass to `got clone`. Every form works in every Git
command that takes a remote:

| URL | what it names | needs |
| --- | --- | --- |
| `got::/path/pointer.json` | a pointer file: the newest snapshot, plus peers | a path the process can read |
| `got::magnet:?xt=urn:btih:…` | one publication, by snapshot info-hash (`x.pe` peer hints optional) | reachable peers, or discovery when the link names none |
| `got::gotp1:…` | the same publication in ~90 characters | reachable peers |
| `got::/path/repo.torrent` | the same publication as a BitTorrent document, with the publisher's addresses | reachable peers |
| `got::got1…` | the repository name, resolved through the DHT | discovery (see below) |
| `got::follow:gotp1:…` | follow the newest publication, falling back to the pinned one | discovery, optionally |

The disk wins over name matching: a locator that names an existing file is always read as that file,
even when the name starts with `got1`. A `got1…` string that is neither a file nor a well-formed
repository ID is refused with the expected shape (`got1` plus 52 base32 characters) instead of being
searched for on the DHT.

`got::follow:` is what `got clone` writes into `origin` when you clone from a link: the mirror is
exactly the publication that was shared, and later fetches ask for the repository's newest one.

## The Git commands that work

```console
$ git clone "got::/tmp/got-share/pointer.json" copy
Cloning into 'copy'...
```

The helper says nothing on success beyond what Git prints: the sequence, the refs and the
verification result are visible with `got resolve` (or `got clone`, which reports them).

Everything below then behaves like any other remote:

| command | behaviour |
| --- | --- |
| `git clone got::… DIR` | verifies the snapshot, builds a bare mirror in the got cache, serves it through `git upload-pack`, checks out the worktree |
| `git fetch` | resolves the origin again; transfers only the chunks the mirror is missing |
| `git pull` | `fetch` + fast-forward, through the same helper |
| `git ls-remote` | lists the snapshot's refs (`refs/heads/*`, `refs/tags/*`) without touching the worktree |
| `git remote add origin got::…` | works; this is exactly what `got clone` records |
| `git remote set-url origin got::…` | works; use it to upgrade an old clone to `got::follow:…` |
| `git clone --depth 1 got::…` | works: the helper serves the whole mirror and Git truncates locally |

A fetch is a contribution, not just a download: while the clone runs, this process serves and
announces the chunks it verified, so the next consumer can get them from you.

## A tour: publish with got, consume with git

One publisher, one git client, and not a single `got` command on the client side. The publisher
serves an existing checkout created with git alone — the whole run is in
[`seeding.md`](seeding.md), the section *Serving a repository that already exists*; here it has
just published that repository under `/tmp/got-docs/notes.pointer`.

```console
$ git clone "got::/tmp/got-docs/notes.pointer" client
Cloning into 'client'...
$ git -C client log --oneline
28b85ea Record the first design decision
e619a5b Initial notes
```

Cloning resolved the pointer, verified the snapshot against its signature, and served the mirror
it built through `git upload-pack`; from here on the remote behaves like any other. The publisher
then commits *"Sign the snapshots too"* and publishes sequence 2; the client catches up with
ordinary git:

```console
$ git -C client fetch
From got::/tmp/got-docs/notes.pointer
   28b85ea..c41e34a  main       -> origin/main
$ git -C client pull --ff-only
Updating 28b85ea..c41e34a
Fast-forward
 DESIGN.md | 1 +
 1 file changed, 1 insertion(+)
```

`git pull --ff-only` is the shape to prefer: publications move forward, so the fast-forward is the
honest update — and it is also the check that notices the one situation git clients need to know
about.

### When the snapshot rewrote a ref

Publications are append-only by convention, not by force: a fork that rebased publishes a
rewritten `main`, and the publish prints a warning when it does
([`seeding.md`](seeding.md), the section *A fork is a clone that publishes*, walks through that
run). A git client that cloned the fork before the rebase sees `origin/main` move without a
fast-forward, and git refuses exactly as it would for any rewritten remote:

```console
$ git -C /tmp/got-docs/fork2client fetch
From got::/tmp/got-docs/fork2.pointer
 + 5a0b383...6ba7f48 main       -> origin/main  (forced update)
$ git -C /tmp/got-docs/fork2client pull --ff-only
hint: Diverging branches can't be fast-forwarded, you need to either:
hint:
hint: 	git merge --no-ff
hint:
hint: or:
hint:
hint: 	git rebase
hint:
hint: Disable this message with "git config set advice.diverging false"
fatal: Not possible to fast-forward, aborting.
```

Nothing is corrupted: the client holds a publication the new one simply does not build on. Git's
own merge resolves it locally, and the result is an ordinary clone of the fork:

```console
$ git -C /tmp/got-docs/fork2client merge origin/main
Merge made by the 'ort' strategy.
 FAQ.md | 3 +++
 1 file changed, 3 insertions(+)
 create mode 100644 FAQ.md
```

A `got` clone in the same position is offered `got pull --merge` and `got rebase` instead of
being left to figure it out — [`seeding.md`](seeding.md) §*Updating a clone* shows both. Which
remedy a publisher prefers is the publisher's call, which is why the publish warns.

## What does not work: push

`got` distributions are public and read-only, so `git push` is refused by name rather than
attempting something that could corrupt a publication:

```console
$ git push
git-remote-got: got repositories are read-only: git push is not supported (follow:gotp1:AS9N3Idjbky7jrnPvvPvFqdB3orA_iEKNI1tSWRG-EwzAQETOzPOUmS__DmZfqsmIWvcqXiyAQTAqACJz3s)
```

There is no force-push, no `receive-pack`, no branch protection to configure: the write path does
not exist. Publish a new snapshot from the source repository instead (`got publish`).

## Environment variables

The helper is a child process of `git`, so flags cannot reach it — settings travel in the
environment. They are the same variables the CLI uses, which is why `got clone` can pass its flags
down.

| variable | meaning | default |
| --- | --- | --- |
| `GOT_CACHE` | client cache root: verified mirrors, downloaded chunks, the torrent database | `$XDG_CACHE_HOME/got`, else `~/.cache/got` |
| `GOT_DHT` | `on`/`off`: whether name resolution through the DHT is allowed | `on` |
| `GOT_DHT_BOOTSTRAP` | comma-separated DHT nodes to start from | the public routers |
| `GOT_DHT_LISTEN` | UDP address the DHT node binds (empty ⇒ every interface) | all interfaces |
| `GOT_PEERS` | comma-separated peer addresses to dial, merged with whatever discovery answers | none |
| `GOT_DEBUG` | `1` restores the torrent libraries' own logging, which is silent by default | unset |
| `GOT_FETCH_TIMEOUT` | bound on one fetch run (`90s`, `10m`, `1h30m`); raises the helper's 10-minute default and `got pull --timeout` when no flag is given | 10m for `git fetch` via the helper |
| `GOT_MAX_UPLOAD` | cap on what this node sends, e.g. `500k`, `2M` (plain bytes/s also accepted) | unlimited |
| `GOT_MAX_DOWNLOAD` | cap on what this node receives | unlimited |
| `GOT_MAX_PEERS` | established connections per torrent | the library's default |

`GOT_PEERS` is the escape hatch for a network where discovery lands on an address the machine
cannot dial:

```console
$ GOT_PEERS=192.168.0.137:58594 git fetch
```

A fetch that legitimately needs longer than the helper's ten-minute bound — a large publication
over slow peers — is raised the same way, before `git fetch`:

```console
$ GOT_FETCH_TIMEOUT=1h30m git fetch
```

Everything a `git` command does is verified before Git sees it: snapshot signature →
repository/format → sequence monotonicity → per-chunk info-hash + SHA-256/size → pack indexing and
`fsck` → applied refs equal the signed refs map. A locator only decides *where* bytes come from.

## How the helper drives Git

`git-remote-got` implements two helper capabilities and nothing else:

```console
$ echo capabilities | git-remote-got origin "got::/tmp/got-share/pointer.json"
option
connect

```

- `option` — every option Git probes for is accepted and ignored; no got behaviour depends on one.
- `connect` — Git asks for `connect git-upload-pack`; the helper resolves the locator, fetches and
  verifies the mirror, then hands its stdin/stdout to `git upload-pack`. That is why fetching and
  cloning both work through one code path, and why serving a Git client still uses canonical Git:
  the client is Git itself.
- `connect git-receive-pack` (a push) is refused with the message above.

Warnings go to stderr prefixed with `got:`, because stdout carries the Git protocol and must never
be polluted.

## Troubleshooting

| symptom | cause and fix |
| --- | --- |
| `exec: "git-remote-got": executable file not found in $PATH` | install the helper, or put the directory holding it on `PATH` |
| `got repositories are read-only: git push is not supported (…)` | expected: there is no write path |
| `got: no dht item found for repository …` | name-only URLs need discovery: set `GOT_DHT_BOOTSTRAP`, or use a pointer/magnet/`gotp1:` link instead of `got1…` |
| `got: cannot follow got1…: … dht discovery is disabled …; using the publication the origin pins` | a warning: `GOT_DHT=off` (or no reachable DHT) means the pinned publication answered from the cache. Nothing failed |
| `got: following got1…: … timed out …; using the publication the origin pins (if the publisher is on this network, add --peer ADDR and run again)` | the name resolved to an address this machine cannot dial (typical on the publisher's own LAN). Add `GOT_PEERS=<lan-address:port>` |
| `invalid magnet link: parameter "tr" is not supported in magnet v1` | got has no trackers: use `x.pe` hints, a bare info-hash with discovery on, or a name |
| clone hangs after `Cloning into …` | no reachable peer holding the bytes. Check the publisher is still serving (`got serve`), and that its address is reachable from this machine |

## Limits worth knowing before you plan around this

- **Public and read-only.** Peer addresses are visible to the swarm; there is no access control and
  no push.
- **Whole snapshots, not partial fetches.** A fetch transfers the chunks the mirror lacks, but
  "fetch just this branch" is not a smaller transfer: refs are chosen at publish time.
- **A pin is reproducible, a follow is not.** A clone from a link is exactly the publication that
  was shared; `got::follow:` later moves it forward. Use the pinned form when you need to reproduce
  an exact state.
- **Interop with third-party BitTorrent clients works for the torrent path, and that is the tested
  boundary.** A mainstream client (aria2c) downloads a publication byte for byte when handed the
  seeder's torrent files through a tracker (`make e2e-interop`, transcript in
  [`platforms.md`](platforms.md)). Clients that would have to find the seeder by magnet or DHT in a
  public swarm are untested, and so is scale beyond one host.
