# Using got with `git`

`got` publishes a Git repository as signed snapshots over BitTorrent. You do not have to use `got`'s
own commands to consume one: `git-remote-got` is a standard Git remote helper, so ordinary
`git clone`, `git fetch`, `git pull` and `git ls-remote` work against a publication — as long as
`git` ≥ 2.40 and the helper binary are installed. So does `git push` — through the seeding daemon
when it holds the repository's key ([Push](#push)); without one it is refused with the remedy.

This page is about that integration. For publishing, sharing and the protocol itself, read
[`seeding.md`](seeding.md) and [`concepts.md`](concepts.md).

> **Terminal provenance:** `console` blocks are historical protocol-v1 interoperability captures,
> not output asserted against the current build. The [real terminal recording](quickstart-transcript.md)
> contains current named executions; command-only blocks remain syntax to adapt.

## Install the two binaries

```console
$ go install github.com/pijalu/got/cmd/got@latest
$ go install github.com/pijalu/got/cmd/git-remote-got@latest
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
| `got::gotp1:…` | the same publication in ~160 characters (ML-DSA-87 identity payload only) | reachable peers |
| `got::/path/repo.torrent` | the same publication as a BitTorrent document, with the publisher's addresses | reachable peers |
| `got::got1…` | the repository name, resolved through the DHT | discovery (see below) |
| `got::follow:gotp1:…` | follow the newest publication, falling back to the pinned one | discovery, optionally |

Pushes read the pointer file and nothing else: a push needs the repository's own pointer —
`got::/path/pointer.json`, conventionally the publisher's `<git-dir>/got/pointer.json` — because
that is what names the writable registered repository. A `follow:` pin is fetch-only. See
[Push](#push).

The disk wins over name matching: a locator that names an existing file is always read as that file,
even when the name starts with `got1` or `got1`. A repository-like string that is neither a file
nor a well-formed ID is refused with the expected shape (`got1` plus 52 base32 characters, or `got1`
plus 128) instead of being searched for on the DHT.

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
| `git remote set-url origin got::…` | works; use it to upgrade an old clone to `got::follow:…` — or to the bare pointer path before a push |
| `git clone --depth 1 got::…` | works: the helper serves the whole mirror and Git truncates locally |
| `git push` | through the key-holding daemon it publishes the next sequence and seeds it ([Push](#push)); without such a daemon it refuses with the remedy |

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

## Push

The anonymous swarm stays read-only: a BitTorrent peer can fetch and seed, but there is no way to
publish into it. The write path is the seeding daemon that holds the repository's signing key and
has it registered writable — `git push` to a `got::` remote hands git's receive-pack conversation
to that daemon, which validates the pushed pack, commits the refs, signs the next sequence and
starts seeding it. The push is the publication; there is no server involved. The full walkthrough
with the daemon-side story and every refusal is [`seeding.md`](seeding.md) §7b; the git-side
shape:

```console
$ git remote set-url origin got::/tmp/got-g11/pointer.json   # push reads the pointer file
$ git config user.name "Dev Clone"; git config user.email "dev@example.com"
$ printf 'pushed through the daemon\n' > pushed.txt
$ git add pushed.txt && git commit -m "pushed commit"
[main e7313ac] pushed commit
 1 file changed, 1 insertion(+)
 create mode 100644 pushed.txt
$ git push origin main
To got::/tmp/got-g11/pointer.json
   4f2bebd..e7313ac  main -> main
```

A second client that cloned the publication before the push just pulls:

```console
$ git pull --ff-only
From got::/tmp/got-g11/pointer.json
   4f2bebd..e7313ac  main       -> origin/main
Updating 4f2bebd..e7313ac
Fast-forward
 pushed.txt | 1 +
 1 file changed, 1 insertion(+)
 create mode 100644 pushed.txt
```

(The clones were made with `GOT_PEERS=<the daemon's swarm address> git clone "got::…", because
this run's publisher had already left the foreground — the daemon keeps seeding, and `GOT_PEERS`
is the git-side way to hand a client its address. The daemon-side story and the resolve/clone
steps proving sequence 2 are in [`seeding.md`](seeding.md) §7b.)

What you get without a daemon that holds the key:

```console
$ git push                                   # origin still the clone's recorded pin (follow:…)
git-remote-got: git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json: follow:/tmp/got-g11/pointer.json: read follow:/tmp/got-g11/pointer.json: stat follow:/tmp/got-g11/pointer.json: no such file or directory
$ GOT_NO_DAEMON=1 git push origin main       # no daemon running at all
git-remote-got: git push needs a running daemon with the repository registered: no daemon policy; start one with 'got daemon start' and register the repository with 'got daemon repo add'
$ git push origin main                       # a daemon that does not hold this repository
git-remote-got: rpc error: code = PermissionDenied desc = remote is read-only: the daemon serving this pointer does not accept pushes
```

There is still no force-push into the swarm and no anonymous write: pushes authenticate to the
daemon, default policy denies ref deletes and non-fast-forward updates, and everything that lands
is signed by the repository key exactly like a `got publish` would sign it. Publish a new snapshot
from the source repository (`got publish`) when you hold the key and prefer the explicit path.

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
| `GOT_VERBOSE` | Numeric 0–3 helper verbosity (error/warn, info, debug, trace); `got` sets this automatically from `-v` flags | 0 |
| `GOT_DEBUG` | `1` restores torrent libraries' debug logging when no explicit verbosity is selected | unset |
| `GOT_FETCH_TIMEOUT` | bound on one fetch run (`90s`, `10m`, `1h30m`); raises the helper's 10-minute default and `got pull --timeout` when no flag is given | 10m for `git fetch` via the helper |
| `GOT_MAX_UPLOAD` | cap on what this node sends, e.g. `500k`, `2M` (plain bytes/s also accepted) | unlimited |
| `GOT_MAX_DOWNLOAD` | cap on what this node receives | unlimited |
| `GOT_MAX_PEERS` | established connections per torrent | the library's default |
| `GOT_NO_DAEMON` | `1` runs the helper without any daemon: fetches stay in-process, pushes refuse with the remedy | unset |
| `GOT_DAEMON_STATE_DIR` | which local daemon a push talks to (state root; also isolates a profile for every daemon-touching command) | `$XDG_STATE_HOME/got`, else `~/.local/state/got` |
| `GOT_DAEMON_ENDPOINT` | address of a remote daemon for pushes; a fetch refuses it — the helper works on the local verified mirror | none |
| `GOT_REMOTE_CA` | CA certificate (PEM) used to authenticate the remote daemon | system roots |
| `GOT_REMOTE_USER` | Basic-auth user on the remote daemon | none |
| `GOT_DAEMON_PASSWORD` | that user's password (a prompt without echo is offered when only the user is set) | none |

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

Everything a `git` command does is verified before Git sees it: ML-DSA-87 snapshot signature and got1 key commitment →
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
- `connect git-receive-pack` (a push) is piped byte for byte through the daemon's authenticated
  receive-pack ([Push](#push)); with no daemon to receive it, refused with the remedy above.

Warnings go to stderr prefixed with `got:`, because stdout carries the Git protocol and must never
be polluted.

## Troubleshooting

| symptom | cause and fix |
| --- | --- |
| `exec: "git-remote-got": executable file not found in $PATH` | install the helper, or put the directory holding it on `PATH` |
| `git push needs the repository's own pointer file: got::<git-dir>/got/pointer.json` | the origin is a pin (`follow:…`) or another locator; pushes read the pointer file — `git remote set-url origin got::<path>/pointer.json` ([Push](#push)) |
| `git push needs a running daemon with the repository registered` | no daemon answered at the state root: start one and register the repository (the full remedy list in [`seeding.md`](seeding.md) §7b) |
| `remote is read-only: the daemon serving this pointer does not accept pushes` | the daemon reached does not hold this repository's writable registration with the signing key — push through the daemon that does ([Push](#push)) |
| `git push needs a canonical git on PATH` / `receive-pack requires canonical git` | push is the one `got` flow that needs git, on both the client and the daemon host; install git ≥ 2.40 there |
| `got: no dht item found for repository …` | name-only URLs need discovery: set `GOT_DHT_BOOTSTRAP`, or use a pointer/magnet/`gotp1:` link instead of `got1…` |
| `got: cannot follow got1…: … dht discovery is disabled …; using the publication the origin pins` | a warning: `GOT_DHT=off` (or no reachable DHT) means the pinned publication answered from the cache. Nothing failed |
| `got: following got1…: … timed out …; using the publication the origin pins (if the publisher is on this network, add --peer ADDR and run again)` | the name resolved to an address this machine cannot dial (typical on the publisher's own LAN). Add `GOT_PEERS=<lan-address:port>` |
| `invalid magnet link: parameter "ws" is not supported in magnet v1` | got honours `tr=` (trackers, [`seeding.md`](seeding.md#trackers)) but has no webseed or discovery service; remove `ws`/`as`/`xs` rather than expecting them to be ignored |
| clone hangs after `Cloning into …` | no reachable peer holding the bytes. Check a seeder is alive (`got daemon status`, or start one with `got serve`) and that its address is reachable from this machine; `GOT_PEERS` names one directly |

## Limits worth knowing before you plan around this

- **Public swarm, keyed writes.** Peer addresses are visible to the swarm; there is no access
  control on the torrent path. The one write path is the daemon's authenticated push ([Push](#push));
  anonymous peers stay read-only.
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
