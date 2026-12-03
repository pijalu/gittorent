# Beginner quickstart: recorded transcript

This is the complete, unedited output of `scripts/documentation-quickstart.sh` run with the two
freshly built binaries in `bin/`. The workflow used isolated caches and daemon state, loopback
listeners, and no DHT or trackers. The harness runs foreground seeders in the background so it can
continue; it sends SIGTERM where an interactive reader presses Ctrl-C. Both signals take the same
graceful shutdown and daemon-handoff path. The final `git fsck` produces no output on success.

Reproduce it from a checkout with:

```sh
make build
work=$(mktemp -d)
sh scripts/documentation-quickstart.sh "$work" "$PWD/bin"
```

```console
# Publisher: initialise and commit
$ got init --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --user 'Publisher <publisher@example.com>'
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
key /private/tmp/got-v1-quickstart-final.yAEH4r/publisher/.git/got/keys/repository.mldsa87.pem
$ printf "%s\n" "# published with got" > "/tmp/got-v1-quickstart-final.yAEH4r/publisher/README.md"
$ got add --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher README.md
$ got commit --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher -m 'first commit'
c741cfa7cce26d2cbc80b3b7a29dcf4b44d70d86

# Publisher: publish, copy the exact share line, and seed
$ got publish --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --listen 127.0.0.1:0 --offline --no-tracker
share gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 1
chunks 1 (new 1, already staged 0)
infohash 845b60b597b16614ec24e5e86996ed2383d4fd80
magnet magnet:?xt=urn:btih:845b60b597b16614ec24e5e86996ed2383d4fd80&dn=got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo.1.snapshot.json&xl=10436&x.pe=127.0.0.1:57044
pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json
seeders [127.0.0.1:57044]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
copy this complete line to the consumer: share gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ

# Consumer: clone only the shared gotp1 locator
$ got clone --offline --no-tracker gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ /tmp/got-v1-quickstart-final.yAEH4r/consumer
Cloning into '/tmp/got-v1-quickstart-final.yAEH4r/consumer'...
remote origin got::follow:gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -1
c741cfa first commit

# Publisher: Ctrl-C hands the foreground seed to the daemon
$ got daemon status
daemon running: pid 36854, version v0.1.2-154-g3e43c02-dirty, protocol 1, uptime 0s
trackers: disabled
swarm: listening on 127.0.0.1:57043
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 2, peers 0, announces 2, tracker_announcing 0
$ got daemon jobs list
no jobs
$ got daemon repo list
got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo	publisher	/private/tmp/got-v1-quickstart-final.yAEH4r/publisher/.git

# Consumer: inspect verified content, torrents, jobs, and transfer totals
$ got daemon status
daemon running: pid 36917, version v0.1.2-154-g3e43c02-dirty, protocol 1, uptime 0s
trackers: disabled
swarm: listening on 127.0.0.1:57056
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 1, peers 0, announces 1, tracker_announcing 0
$ got daemon jobs list
no jobs
$ got cache info --cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache
cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache
chunks 1 packs 233 bytes
repositories 1 total 39772 bytes
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
  sequence 1
  snapshots 1 1
  bytes 39539

# Publisher: authenticated push from a second publisher checkout
$ got clone --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout
Cloning into '/tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout'...
remote origin got::follow:/tmp/got-v1-quickstart-final.yAEH4r/pointer.json
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout remote set-url origin got::/tmp/got-v1-quickstart-final.yAEH4r/pointer.json
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout config user.name Publisher
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout config user.email publisher@example.com
$ printf "%s\n" "published through got push" > "/tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout/pushed.txt"
$ got add --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout pushed.txt
$ got commit --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout -m 'pushed commit'
c2e719c171bda9e11c52dab43548318d70bcba9c
$ (cd /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout && got push origin main)
To got::/tmp/got-v1-quickstart-final.yAEH4r/pointer.json
   c741cfa..c2e719c  main -> main
$ got resolve --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --offline --no-tracker
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 2
digest c88403c856c10a056b177d0507651604e8be3433b41fc26f6851afea3b7288a1
head refs/heads/main c2e719c171bda9e11c52dab43548318d70bcba9c
cached false
ref refs/heads/main c2e719c171bda9e11c52dab43548318d70bcba9c
artifact 7b9526796ecc85a2c74910c84f8c1ef9f15347d7 01c8673249a6a39629571dbe3e134c302bbbc758f25dd77276e85e80ebe7f0c9 506 bytes

# Consumer: pull sequence 2 from the publisher daemon
$ got pull --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
from c741cfa
to c2e719c
ref refs/heads/main
fast-forward c741cfa..c2e719c
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 2, peers 0, announces 2, tracker_announcing 0

# Consumer: make a local commit while the publisher moves to sequence 3
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer config user.name Consumer
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer config user.email consumer@example.com
$ printf "%s\n" "consumer local change" > "/tmp/got-v1-quickstart-final.yAEH4r/consumer/local-note.txt"
$ got add --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer local-note.txt
$ got commit --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer -m 'consumer note'
90bf6922b0a4b898cdf538245223cbcf509eed8e
$ printf "%s\n" "a second publisher update" > "/tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout/pushed-again.txt"
$ got add --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout pushed-again.txt
$ got commit --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout -m 'second pushed commit'
f656bc4ad84734dba06a93b8111965af33283c75
$ (cd /tmp/got-v1-quickstart-final.yAEH4r/publisher-checkout && got push origin main)
To got::/tmp/got-v1-quickstart-final.yAEH4r/pointer.json
   c2e719c..f656bc4  main -> main

# Consumer: diverged pull records upstream, then rebase replays the local commit
$ got pull --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
got: main and the snapshot have diverged; run 'got pull --merge' to create a merge commit, or 'got rebase' to replay main onto it
$ got rebase --repo /tmp/got-v1-quickstart-final.yAEH4r/consumer
rebased 1 commit(s) onto 7309560
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer log --oneline -3
7309560 consumer note
f656bc4 second pushed commit
c2e719c pushed commit
$ git -C /tmp/got-v1-quickstart-final.yAEH4r/consumer fsck --strict --no-dangling --no-progress

# Consumer: explicit cache seeding and final monitoring
$ got seed --cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache --listen 127.0.0.1:0 --offline --no-tracker
got: serving without announcing: discovery is off
cache /tmp/got-v1-quickstart-final.yAEH4r/consumer-cache
torrents 4
seeders [127.0.0.1:57070 127.0.0.1:57070 127.0.0.1:57071 127.0.0.1:57071]
torrent 0b8d5ad7953477d1d2060044fc2795f8ed8b79fe
torrent 7b9526796ecc85a2c74910c84f8c1ef9f15347d7
torrent 845b60b597b16614ec24e5e86996ed2383d4fd80
torrent d679d7f500bb85f5ff5652ac56ce04e76aaa84f6
serving; press ctrl-c to stop
$ got daemon statistics
verified downloaded 0 B, uploaded 0 B; repositories 1, torrents 2, peers 0, announces 2, tracker_announcing 0
$ got daemon jobs list
no jobs
$ got resolve --packed gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuAYRbYLWXsWYU7CTl6GmW7SOD1P2AAQR_AAAB3tQ --offline --no-tracker
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 1
digest b3f1646313ac2c538fd6cbf43c16ef9fa58fe8f7f56af4736e8875f4ad456560
head refs/heads/main c741cfa7cce26d2cbc80b3b7a29dcf4b44d70d86
cached true
ref refs/heads/main c741cfa7cce26d2cbc80b3b7a29dcf4b44d70d86
artifact 0b8d5ad7953477d1d2060044fc2795f8ed8b79fe 020f79b453c0ee9f0a32d9f906c2de041386b9d4ba4024c424b3da984b2ed337 233 bytes
$ got resolve --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --peer 127.0.0.1:57043 --offline --no-tracker
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 3
digest 1fa7ea74341c99de6c9bf85ac024379b4fc79e3556ecc95dc49c3ae58c4501f2
head refs/heads/main f656bc4ad84734dba06a93b8111965af33283c75
cached false
ref refs/heads/main f656bc4ad84734dba06a93b8111965af33283c75
artifact d679d7f500bb85f5ff5652ac56ce04e76aaa84f6 97680410094384f54f85721f509434ac06a341393fb20234763c492035e29e12 748 bytes

# Publisher: explicit serve recovery after stopping the daemon
$ got daemon stop
daemon stopped
$ got serve --repo /tmp/got-v1-quickstart-final.yAEH4r/publisher --pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json --listen 127.0.0.1:0 --offline --no-tracker
share gotp1:AW39gBjn0ajtxbU9lgacOyvUkCkRViYkm5YvyhmkFVEkiGRHEqw3cu8xUpc6CoHiyPL9v43XQcFHDuZuliOapP-6JsxHHDZw5TZ_3_7l3UyuA234jcO0lxOBO4RykInSi5J5sz4-AQR_AAAB3vA
repository got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo
sequence 3
chunks 1 (new 0, already staged 1)
infohash 6df88dc3b49713813b84729089d28b9279b33e3e
magnet magnet:?xt=urn:btih:6df88dc3b49713813b84729089d28b9279b33e3e&dn=got1nx6yaghh2guo3rnvhwlanhb3fpkjakirkytcjg4wf7fbtjavkesiqzchckwdo4xpgfjjooqkqhrmr4x5x6g5oqobi4hom3uweonkj752e3geohbwodstm76773s52tfo.3.snapshot.json&xl=10498&x.pe=127.0.0.1:57072
pointer /tmp/got-v1-quickstart-final.yAEH4r/pointer.json
seeders [127.0.0.1:57072]
publications [1 2 3]
serving; press ctrl-c to stop
to let someone else clone this repository, send them the line above starting with "share"
$ got daemon status
daemon running: pid 37121, version v0.1.2-154-g3e43c02-dirty, protocol 1, uptime 0s
trackers: disabled
swarm: listening on 127.0.0.1:57073
$ got daemon statistics
verified downloaded 0 B, uploaded 1487 B; repositories 2, torrents 6, peers 0, announces 6, tracker_announcing 0
$ got daemon stop
daemon stopped
$ got daemon stop
daemon stopped

quickstart workflow: PASS
```
