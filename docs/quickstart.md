# Beginner publisher and consumer quickstart

Use this guide when you want a complete first publication and a separate consumer clone. Commands
marked `sh` are procedures to adapt; console output is copied from the real recorded run in
[the quickstart transcript](quickstart-transcript.md). No output in this guide was invented.

## Before you start

Install **both** programs as described in [the README](../README.md#install): `got` and
`git-remote-got`. From a source checkout, `make build` puts both in `bin/`; add that directory to
`PATH`. Publishing needs no canonical Git binary. The optional `got push` path needs Git 2.40 or
newer on both the pushing machine and the publisher's daemon host.

Publish **public repositories only**. Torrents expose peer addresses and have no access control.
The examples below use `demo` for the publisher's checkout and `consumer` for the other checkout.
Replace those paths, the identity, and the example locator with your own values.

## Publisher quickstart

The outcome is a signed repository publication, a locator you can send to somebody else, and a
local daemon that keeps the verified content available after the publish command exits.

### 1. Initialise and make the first commit

`got init` creates the checkout if necessary, records your commit identity, and creates two separate
keys: ML-DSA-87 authenticates publications; Ed25519 signs only BEP-44 discovery records. The `got1`
repository identity commits to the ML-DSA-87 key.

```sh
got init --repo demo --user "Your Name <you@example.com>"
printf '# My public project\n' > demo/README.md
got add --repo demo README.md
got commit --repo demo -m "first commit"
```

Back up `.git/got/keys/` privately and never commit or send it. Losing the authentication key means
creating a different repository identity. This is the corresponding part of the real run:

```console
$ got init --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --user 'Publisher <publisher@example.com>'
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
key /private/tmp/got-v1-quickstart-final.yAEH4r/publisher/.git/got/keys/repository.mldsa87.pem
$ got add --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher README.md
$ got commit --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher -m 'first commit'
c741cfa7cce26d2cbc80b3b7a29dcf4b44d70d86
```

### 2. Publish and start seeding

Use a pointer path outside the checkout if several publisher checkouts will share it. Keep this
command running while the first consumer clones:

```sh
got publish --repo demo --pointer "$PWD/pointer.json"
```

The command verifies and signs the snapshot, writes the pointer last, prints a fresh locator, and
then seeds in the foreground. On Ctrl-C, the automatically started per-user daemon takes over. If
you disabled or stopped that daemon, the publication stops being available when the foreground
process exits unless another peer seeds it.

The recorded loopback run used `--offline --no-tracker` and a loopback listener so it contacted no
public service. Its output (the longer magnet line omitted here) was:

```console
$ got publish --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --listen 127.0.0.1:0 --offline --no-tracker
share gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 1
chunks 1 (new 1, already staged 0)
infohash 845b60b597b16614ec24e5e86996ed2383d4fd80
pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json
seeders [127.0.0.1:57044]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
```

Wait for `serving; press ctrl-c to stop` before cloning. `sequence 1` is the first publication;
`seeders` is the address the consumer must be able to reach. A loopback address such as `127.0.0.1`
works only on the same machine. For another machine, use the default listener or supply a routable
`--listen` address and any required firewall/NAT configuration.

### 3. Share exactly this

Send the **entire `share gotp1:…` output line**, including the word `share`, in a message that does
not wrap, truncate, or add an ellipsis. The consumer uses the `gotp1:` token from that line as the
clone locator. The token pins this exact publication; the clone also records a `follow:` origin so
later pulls can discover newer publications.

- Send the complete current `share` line to a new consumer.
- Existing consumers normally need only `got pull`, not a new locator.
- Do **not** send `.git/got/keys/`, the ML-DSA-87 private key, or your daemon credentials.
- Do **not** send `pointer.json` as an off-machine locator: it names machine-local paths. It is useful
  on the same machine, CI, or a shared disk. Use the `share` line between machines.
- If the listen address changes or an old pinned publication is no longer seeded, run `got serve`
  and send the fresh `share` line it prints.

### 4. Monitor and recover seeding

Run these in a second terminal:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got daemon repo list
got daemon repo show got1…
```

Healthy `status` says `daemon running` and shows a swarm listener. Healthy `statistics` has at least
one repository and one torrent. `verified downloaded` and `uploaded` count verified bytes, not merely
network traffic; uploaded bytes rise after another peer fetches from you. `peers 0` is normal when
idle. `no jobs` means no background work is pending, not that seeding stopped.

To diagnose a locator instead of the daemon, run `got resolve --packed 'gotp1:…'`. Check the printed
repository, sequence, head, and `cached` field. `cached true` proves a verified local copy answered;
it does not prove a remote seeder is online.

If the daemon is stopped or its registration is missing, restart publication seeding explicitly:

```sh
got serve --repo demo --pointer "$PWD/pointer.json"
```

`got serve` re-seeds recorded publications without making a new sequence and prints a fresh `share`
line. Ctrl-C again hands the swarm to the daemon. `got daemon stop` deliberately stops that daemon's
seeding; do not mistake this for stopping only one foreground command.

### 5. Publish an update, or push through the publisher daemon

The simple path in the original publisher checkout needs no Git binary:

```sh
got add --repo demo .
got commit --repo demo -m "next change"
got publish --repo demo --pointer "$PWD/pointer.json"
```

For an authenticated **push** from another publisher checkout, first meet all three requirements:
Git 2.40+ on the client and daemon host, a running daemon registered with the publisher source, and
the ML-DSA-87 key in that source. `init` and `publish` register it automatically. Then set the
pointer remote once, commit, and push:

```sh
got clone --pointer "$PWD/pointer.json" publisher-checkout
git -C publisher-checkout remote set-url origin "got::$PWD/pointer.json"
git -C publisher-checkout config user.name "Your Name"
git -C publisher-checkout config user.email "you@example.com"
printf 'published through got push\n' > publisher-checkout/pushed.txt
got add --repo publisher-checkout pushed.txt
got commit --repo publisher-checkout -m "pushed commit"
(cd publisher-checkout && got push origin main)
got resolve --pointer "$PWD/pointer.json"
```

A stranger's consumer checkout has no signing key and receives a read-only refusal. Do not run
`got init` in that consumer to bypass the boundary: that creates a separate fork identity. The real
push reached sequence 2 and printed:

```console
$ (cd /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout && got push origin main)
To got::/tmp/got-v1-quickstart-final.yAEH4r/pointer.json
   c741cfa..c2e719c  main -> main
$ got resolve --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --offline --no-tracker
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 2
head refs/heads/main c2e719c171bda9e11c52dab43548318d70bcba9c
cached false
```

## Consumer quickstart

The outcome is an ordinary local checkout of the exact signed publication the publisher shared, a
way to follow later publications, and a verified cache that can seed other consumers. You do not
receive the publisher's private key and cannot push to the publisher's repository.

### 1. Clone the shared publication

Read the complete message from the publisher. Copy only the `gotp1:` token—not the label `share` and
not an ellipsis—into the quoted locator argument below. Choose a new target directory:

```sh
got clone 'gotp1:…' consumer
cd consumer
got remote
```

This real clone used only the packed locator (plus loopback-only discovery flags):

```console
$ got clone --offline --no-tracker gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ /tmp/got-v1-quickstart-final.yAEH4r/consumer
Cloning into '/tmp/got-v1-quickstart-final.yAEH4r/consumer'...
remote origin got::follow:gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -1
c741cfa first commit
```

The initial checkout is the publication pinned by the link. `follow:` in `origin` tells later pulls
to ask for the newest publication and to fall back to that pin when discovery cannot answer.

### 2. Pull the publisher's next publication

From inside the clone, normally run:

```sh
got pull
```

For a hermetic test with no DHT, the recorded run supplied the pointer and live daemon peer
explicitly. A fast-forward looked like this:

```console
$ got pull --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
from c741cfa
to c2e719c
ref refs/heads/main
fast-forward c741cfa..c2e719c
```

`Already up to date.` means the verified cache already holds that publication. Use
`got resolve --pointer /path/to/pointer.json`, `got resolve --packed 'gotp1:…'`, or the equivalent
locator flag to inspect the signed head before pulling.

### 3. Rebase local changes after divergence

Make local commits with your own identity. This example uses canonical Git only to set that identity;
`got add`, `got commit`, `got pull`, and `got rebase` do not require it.

```sh
git config user.name "Your Name"
git config user.email "you@example.com"
printf 'my local note\n' > local-note.txt
got add local-note.txt
got commit -m "consumer note"
```

If the publisher moves forward before you pull, `got pull` refuses the divergence and records the
new snapshot tip at `refs/remotes/origin/<branch>`. Replay your local commits onto that tip:

```sh
got pull       # reports the divergence; no local commit is lost
got rebase
got log --oneline -3
```

The real refusal and rebase were:

```console
$ got pull --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
got: main and the snapshot have diverged; run 'got pull --merge' to create a merge commit, or 'got rebase' to replay main onto it
$ got rebase --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer
rebased 1 commit(s) onto 7309560
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -3
7309560 consumer note
f656bc4 second pushed commit
c2e719c pushed commit
```

`got pull --merge` is the alternative when you want a merge commit instead of rewritten local
history. Rebase keeps authors and messages but creates new commit IDs. Neither operation gives you
the publisher's key or permission to publish over the publisher's repository.

### 4. Keep verified content available and monitor it

Cloning and pulling start or reuse your local daemon automatically. Inspect its swarm, registered
content, transfer totals, and jobs with:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
got resolve --packed 'gotp1:…'
```

A running status, a nonzero torrent count, and the expected repository/sequence in `cache info` are
the basic health checks. `jobs list` explains current background work. `statistics` separates active
peers from verified byte totals; zero peers while idle is healthy. `cached true` from `resolve` means
the answer came from your verified cache, not that a publisher is reachable.

To serve everything in that cache explicitly, run this foreground command and leave it running:

```sh
got seed
```

The recorded cache held four torrents (snapshot and chunk documents across retained publications):

```console
$ got seed --cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache --listen 127.0.0.1:0 --offline --no-tracker
got: serving without announcing: discovery is off
cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache
torrents 4
seeders [127.0.0.1:57070 127.0.0.1:57070 127.0.0.1:57071 127.0.0.1:57071]
serving; press ctrl-c to stop
```

Ctrl-C hands the cache seed to the consumer daemon. Use a dedicated `GOT_CACHE` if you do not want
one command to advertise other verified repositories in your normal cache. `got cache prune
--keep 2 --dry-run` previews cleanup; remove `--dry-run` only after checking the report.

### 5. If something does not work

| Symptom | Action |
| --- | --- |
| `invalid packed link` | Ask for the entire `share gotp1:…` line again; remove the `share` label when constructing the `got clone` argument, but change nothing in the `gotp1:` token. |
| Clone or pull cannot find peers | Ask the publisher to run `got serve` and send a fresh line. On a LAN/direct test, use the printed seeder as `--peer HOST:PORT`. No locator can help when nobody with the bytes is reachable. |
| A repository ID or peer-less magnet cannot resolve | Enable discovery (`GOT_DHT=on`), configure `GOT_DHT_BOOTSTRAP` for a private swarm, or use a locator carrying a live peer. `--offline` deliberately disables this discovery. |
| `cached true` but the publisher is offline | This is a valid offline read from your cache, not proof of remote availability. Check `got daemon status` and `statistics` for your own seeding health. |
| Pull says the branch and snapshot diverged | Run `got rebase` to replay local commits, or `got pull --merge` to retain both histories in a merge commit. |
| Push says the remote is read-only | Expected for another person's repository. Only the publisher's writable daemon holds the key. Publish a separate fork identity instead of trying to bypass this. |
| Daemon is not running | `got daemon start`, then inspect `got daemon repo list` and `got daemon statistics`. Publisher recovery is `got serve`; cache-only recovery is `got seed`. |

## Reproduce and validate this guide

The [complete real transcript](quickstart-transcript.md) records init, commit, publish, the exact
shared locator, clone, daemon takeover, two pushes, pull, diverged pull, rebase, cache seeding,
serve recovery, monitoring, and `git fsck` verification. Run it again from a checkout:

```sh
make build
work=$(mktemp -d)
sh scripts/documentation-quickstart.sh "$work" "$PWD/bin"
# Expected final line: quickstart workflow: PASS
```

The same script runs as `TestE2EDocumentationQuickstarts` in `make e2e`. For deeper operation, see
[the publisher and seeding guide](seeding.md), [the plain-Git guide](git.md), and
[the agent operating manual](../skills/got/SKILL.md).
