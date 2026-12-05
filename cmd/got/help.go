// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// helpEntry is one command's help topic: `got help COMMAND` and `got COMMAND
// --help` print the same thing. The synopsis is spelled out rather than derived
// from the FlagSet because the flag package can only print names and defaults,
// and a user reading `got help clone` needs to see which combinations are legal
// (exactly one locator, the optional directory, the positional repository ID).
type helpEntry struct {
	summary string   // one line, the title of the topic
	usage   []string // synopsis lines, without the leading "got "
	notes   []string // paragraphs printed under the synopsis
	flags   []string // flag reference lines, one per flag
}

// daemonFlagsHelp is the shared flag block for the daemon policy that
// plan/daemon.md §8 gives every transfer/publication command plus
// registration-only init. One variable keeps the six topics consistent.
var daemonFlagsHelp = strings.Join([]string{
	`--daemon MODE        daemon policy: auto, off, local, or remote (default "auto")`,
	`--no-daemon          run direct, without starting or contacting a daemon`,
	`--daemon-endpoint HOST:PORT  administer a remote daemon instead of the local one`,
	`--daemon-state-dir DIR  daemon state root (isolates registry, cache, IPC, logs)`,
}, "\n")

var trackerFlagsHelp = strings.Join([]string{
	`--tracker URL        announce tier instead of the default list; repeatable, commas join siblings (default $GOT_TRACKERS)`,
	`--tracker-list FILE_OR_URL  read announce tiers from a file or HTTP(S) URL (default $GOT_TRACKER_LIST)`,
	`--no-tracker         disable every tracker announce and carrier URL; DHT behavior is unchanged`,
}, "\n")

// helpTopics is the single place a command is documented. Every command run
// dispatches must have an entry: TestEveryCommandHasAHelpTopic fails otherwise,
// which is what keeps the binary's help from rotting.
var helpTopics = map[string]helpEntry{
	"init": {
		summary: "create a repository here if needed, and the signing key it publishes with",
		usage: []string{
			`got init [--repo PATH] [--branch NAME] [--bare] [--user "Name <email>"]`,
		},
		notes: []string{
			"Creates the repository at PATH when there is none, sets its default branch, records",
			"the --user identity in the repository config (so later `got commit` is attributable",
			"without any environment variable), and mints independent Ed25519 BEP-44 discovery",
			"and ML-DSA-87 snapshot-authentication keys. Repositories use got1 from the start.",
			"",
			"It is idempotent and additive: on an existing repository it records the --user identity",
			"when one is given, sets nothing else, and reuses the key already there — which is how a",
			"`git init`-ed project becomes publishable.",
			"",
			"Prints the repository ID and the key path. The key never leaves the machine.",
		},
		flags: []string{
			`--repo PATH          repository to initialise (default ".")`,
			`--branch NAME        default branch when a repository is created here (default "main")`,
			`--bare               create a bare repository (no worktree)`,
			`--user "Name <email>"  identity to record in the repository`,
			daemonFlagsHelp,
		},
	},
	"publish": {
		summary: "publish a snapshot of the repository and seed it",
		usage: []string{
			"got publish [--repo PATH] [--pointer PATH] [--listen ADDR] [--torrent PATH]",
			"            [--bootstrap NODES] [--peer ADDRS] [--tracker URL] [--no-announce] [--offline]",
		},
		notes: []string{
			"Packs the reachable history, signs a manifest with the repository key, splits it into",
			"content-addressed chunks, seeds them over BitTorrent, and writes a pointer (or prints a",
			"magnet link) that a cloner can verify. Every publication bumps the sequence; a cloner",
			"refuses a sequence that goes backwards.",
			"",
			"It then seeds until interrupted. `got serve` re-seeds every recorded publication",
			"without publishing a new one.",
			"",
			"Trackers are on by default: got refreshes ngosang/trackerslist trackers_best once a day,",
			"trying GitHub and its mirrors before cached and embedded copies. --tracker or",
			"--tracker-list replaces that set; --no-tracker strips it from every publication carrier.",
		},
		flags: []string{
			`--repo PATH          path inside the repository to publish (default ".")`,
			`--pointer PATH       pointer file location (default <git-dir>/got/pointer.json)`,
			`--listen ADDR        torrent listen address (default ":0", every interface)`,
			`--torrent PATH       also write the publication as a .torrent file at this path`,
			daemonFlagsHelp,
			`--bootstrap NODES    comma-separated DHT nodes to start from (default: the public routers)`,
			`--peer ADDRS         comma-separated peer addresses to dial directly (no discovery needed)`,
			trackerFlagsHelp,
			`--no-announce        seed without DHT or tracker announces; publication carriers stay intact`,
			`--offline            forbid network discovery; use only hints and the cache`,
			`--chunk-bytes SIZE   chunk size to aim for, e.g. 256k (default 512k, or GOT_CHUNK_BYTES)`,
			`--max-upload RATE    cap what this seeder sends, e.g. 500k (default unlimited, or GOT_MAX_UPLOAD)`,
			`--max-download RATE  cap what this node receives (default unlimited, or GOT_MAX_DOWNLOAD)`,
			`--max-peers N        cap established connections per torrent (default the library's, or GOT_MAX_PEERS)`,
		},
	},
	"serve": {
		summary: "re-seed every recorded publication without publishing a new snapshot",
		usage: []string{
			"got serve [--repo PATH] [--pointer PATH] [--listen ADDR] [--torrent PATH]",
			"          [--bootstrap NODES] [--peer ADDRS] [--tracker URL] [--no-announce] [--offline]",
		},
		notes: []string{
			"Reads the pointer `got publish` left behind, verifies it still matches the local",
			"chunks, and seeds it again. Publications archived under <git-dir>/got/publications",
			"come back too, as long as their chunks are still staged; one whose files are gone",
			"is skipped with a warning. Nothing is re-packed and the sequence does not move, so",
			"a cloner sees the same snapshot it saw before.",
		},
		flags: []string{
			`--repo PATH          path inside the repository to serve (default ".")`,
			daemonFlagsHelp,
			`--pointer PATH       pointer file to re-seed (default <git-dir>/got/pointer.json)`,
			`--listen ADDR        torrent listen address (default ":0", every interface)`,
			`--torrent PATH       also write the publication as a .torrent file at this path`,
			`--bootstrap NODES    comma-separated DHT nodes to start from (default: the public routers)`,
			`--peer ADDRS         comma-separated peer addresses to dial directly`,
			trackerFlagsHelp,
			`--no-announce        seed without DHT or tracker announces; publication carriers stay intact`,
			`--offline            forbid network discovery; use only hints and the cache`,
			`--max-upload RATE    cap what this seeder sends, e.g. 500k (default unlimited, or GOT_MAX_UPLOAD)`,
			`--max-download RATE  cap what this node receives (default unlimited, or GOT_MAX_DOWNLOAD)`,
			`--max-peers N        cap established connections per torrent (default the library's, or GOT_MAX_PEERS)`,
		},
	},
	"seed": {
		summary: "serve and announce everything the cache holds (be a peer)",
		usage: []string{
			"got seed [--cache DIR] [--listen ADDR] [--bootstrap NODES] [--tracker URL] [--no-announce] [--offline]",
		},
		notes: []string{
			"Serves the chunks and snapshot documents already downloaded into the got cache, so a",
			"clone you made keeps working for the next cloner. No repository is needed.",
		},
		flags: []string{
			`--cache DIR          cache root to serve (default GOT_CACHE or the XDG cache)`,
			daemonFlagsHelp,
			`--listen ADDR        torrent listen address (default ":0", every interface)`,
			`--bootstrap NODES    comma-separated DHT nodes to start from (default: the public routers)`,
			`--peer ADDRS         comma-separated peer addresses to dial directly`,
			trackerFlagsHelp,
			`--no-announce        seed without DHT or tracker announces; publication carriers stay intact`,
			`--offline            forbid network discovery; use only hints and the cache`,
			`--max-upload RATE    cap what this seeder sends, e.g. 500k (default unlimited, or GOT_MAX_UPLOAD)`,
			`--max-download RATE  cap what this node receives (default unlimited, or GOT_MAX_DOWNLOAD)`,
			`--max-peers N        cap established connections per torrent (default the library's, or GOT_MAX_PEERS)`,
		},
	},
	"resolve": {
		summary: "verify a pointer, magnet link, packed link, torrent file or repository name and print the snapshot",
		usage: []string{
			"got resolve --pointer PATH [--id REPOSITORY] [--peer ADDRS]",
			"got resolve --magnet URI [--id REPOSITORY]",
			"got resolve --packed gotp1:…",
			"got resolve --torrent FILE.torrent",
			"got resolve --id got1… [--timeout 2m]",
		},
		notes: []string{
			"Resolves the way `got clone` would and stops at the verified snapshot: repository ID,",
			"sequence, digest, head, every ref and every artifact, then prints what it took from the",
			"cache. It is the read-only way to check a publication is reachable and intact.",
			"",
			"Give exactly one locator. --id resolves through the DHT, the others need no network.",
		},
		flags: []string{
			`--pointer PATH       pointer file to resolve`,
			`--magnet URI         magnet link to resolve`,
			`--packed gotp1:…     packed link to resolve (about 160 characters)`,
			`--torrent PATH       .torrent file to resolve`,
			`--id got1…           expected repository ID, or the only locator (DHT)`,
			`--timeout DURATION   bound on a magnet resolution (default 2m)`,
			`--bootstrap NODES    comma-separated DHT nodes to start from`,
			`--peer ADDRS         comma-separated peer addresses to dial directly`,
			`--offline            forbid network discovery; use only hints and the cache`,
			trackerFlagsHelp,
		},
	},
	"clone": {
		summary: "clone a published repository through the got remote helper",
		usage: []string{
			"got clone --pointer PATH [--] [DIRECTORY]",
			"got clone --magnet URI [--] [DIRECTORY]",
			"got clone gotp1:… [DIRECTORY]",
			"got clone --torrent FILE.torrent [--] [DIRECTORY]",
			"got clone --id got1… [DIRECTORY]",
			"got clone got1… [DIRECTORY]",
			"got clone POINTER.json [DIRECTORY]",
		},
		notes: []string{
			"Runs `git clone` with the got remote helper in front of it, so what lands on disk is an",
			"ordinary Git clone: a verified bare mirror in the cache serves as the source, and the",
			"worktree is checked out with canonical git. Re-running it on an existing clone fetches",
			"the next snapshot instead of failing.",
			"",
			"Give exactly one locator and an optional target directory. Without a target, got uses the",
			"canonical got1 repository ID. If the locator cannot supply a valid ID, name a target explicitly.",
			"A locator can be the first argument, so a pasted magnet or `gotp1:…` link, a pointer path or",
			"a repository ID works as-is. A path that",
			"exists on disk is always read as a file, even one whose name starts with `got1`. --id",
			"resolves through the DHT; the others need no network.",
			"",
			"A locator that pins one publication is recorded in `origin` with a `follow:` marker: the",
			"clone is exactly the publication that was shared, and later `got pull` or `git pull` follows",
			"the repository's newest one.",
		},
		flags: []string{
			`--pointer PATH       pointer file to clone from`,
			`--magnet URI         magnet link to clone from`,
			`--packed gotp1:…     packed link to clone from (about 160 characters)`,
			`--torrent PATH       .torrent file to clone from (recorded as its magnet link)`,
			`--id got1…           repository ID to resolve through the DHT`,
			`--bootstrap NODES    comma-separated DHT nodes to start from`,
			`--peer ADDRS         comma-separated peer addresses to dial directly`,
			`--offline            forbid network discovery; use only hints and the cache`,
			trackerFlagsHelp,
			daemonFlagsHelp,
		},
	},
	"cache": {
		summary: "inspect the cache, and drop what no retained snapshot references",
		usage: []string{
			"got cache info [--cache DIR]",
			"got cache prune [--keep N] [--dry-run] [--cache DIR]",
		},
		notes: []string{
			"A cache only grows by design: every verified snapshot stays so the clone keeps working",
			"offline and so the rollback guard keeps its evidence. That is the right default and the wrong",
			"end state for a subscriber to an active repository, which ends up holding every publication",
			"it ever saw.",
			"",
			"`info` prints the root, how many repositories and chunk packs it holds, and per repository the",
			"highest verified sequence, the snapshots on disk and the bytes they occupy. `prune` keeps the",
			"newest N snapshots per repository, plus every snapshot at or above the sequence the state record",
			"names (pruning never resolves a disagreement between the disk and the guard), and deletes the",
			"chunk packs that no retained snapshot references, plus their torrent documents.",
			"",
			"Three things are never removed, because losing them would cost the user something real: the",
			"state record that enforces sequence monotonicity, the mirror of the newest verified snapshot",
			"(offline work), and the torrent database. `--dry-run` reports what would go and changes",
			"nothing.",
			"",
			"With a compatible local daemon running, `prune` asks it to quiesce the selected cache, prune,",
			"and resume the surviving seeds. Without a daemon it prunes directly. Daemon policy flags apply",
			"only to `prune`; `--no-daemon` bypasses coordination explicitly.",
		},
		flags: []string{
			`--cache DIR          cache root to work on (default: GOT_CACHE, else the user cache)`,
			`--keep N             snapshots to keep per repository, newest first (default 2)`,
			`--dry-run            report what would be removed and change nothing`,
			daemonFlagsHelp,
		},
	},

	"daemon": {
		summary: "control the local seeding daemon",
		usage: []string{
			"got daemon start [--foreground] [--tracker URL]",
			"got daemon start --remote-listen ADDR --remote-tls-cert FILE --remote-tls-key FILE",
			"                 --remote-basic-file FILE [--remote-source-roots DIRS] [--remote-public]",
			"got daemon stop",
			"got daemon status [--json]",
			"got daemon statistics [--json]",
			"got daemon repo add PATH | list | show REPOSITORY | remove REPOSITORY",
			"got daemon repo rescan [REPOSITORY]",
			"got daemon jobs list | show JOB_ID | cancel JOB_ID | watch JOB_ID",
		},
		notes: []string{
			"The daemon seeds every repository got knows, survives the CLI that started it, and",
			"has no idle shutdown. It is one daemon per user, started for local operations only;",
			"a remote host is administered by running got there.",
			"",
			"GOT_DAEMON_STATE_DIR isolates the state root (tests, profiles). GOT_DAEMON_ENDPOINT",
			"selects a remote daemon for client commands (status, statistics, repo); authenticate",
			"it with --remote-ca-file/$GOT_REMOTE_CA, --remote-basic-user/$GOT_REMOTE_USER and a",
			"password from $GOT_DAEMON_PASSWORD or an echo-free terminal prompt. start/stop always",
			"administer the local host and refuse a remote endpoint. A wildcard remote bind needs",
			"the explicit --remote-public confirmation.",
		},
		flags: []string{
			`--foreground         run in this terminal instead of detaching (service managers use this)`,
			trackerFlagsHelp,
			`--json               machine-readable output (status, statistics, repo list/show, jobs list/show)`,
			`--remote-listen ADDR  opt-in remote control listener, host:port (requires the other remote flags)`,
			`--remote-tls-cert FILE  TLS server certificate PEM for the remote listener`,
			`--remote-tls-key FILE  TLS server private key PEM for the remote listener`,
			`--remote-basic-file FILE  operator-provisioned Basic credential database (JSON)`,
			`--remote-source-roots DIRS  directories a remote administrator may register repositories from`,
			`--remote-public      confirm a wildcard remote bind (0.0.0.0 or [::]) exposed beyond loopback`,
			`--remote-ca-file F   CA PEM used to authenticate a remote daemon (default $GOT_REMOTE_CA, else system roots)`,
			`--remote-basic-user U  Basic auth user for a remote daemon (default $GOT_REMOTE_USER)`,
		},
	},
	"pull": {
		summary: "update a clone to the newest published snapshot, without git",
		usage: []string{
			"got pull [--repo PATH]",
			"got pull [--repo PATH] --pointer PATH | --magnet URI | --packed gotp1:… | --torrent FILE | --id got1…",
		},
		notes: []string{
			"Fetches and verifies the newest snapshot of the origin this working copy was cloned from,",
			"then fast-forwards the checked-out branch and brings the files with it — the update half of",
			"`got clone`, with no `git` binary involved.",
			"",
			"With no locator flag the clone's own origin is used, so `got pull` in a fresh clone needs no",
			"arguments. A clone made from a link records it with a `follow:` marker: the clone itself is",
			"the publication that was shared, and later pulls follow the newest one, falling back to the",
			"pin when the name cannot be resolved. `--follow` applies the same behaviour to a locator you",
			"typed.",
			"",
			"A branch that has diverged from the snapshot is refused with the reason, and the snapshot's",
			"tip is recorded at refs/remotes/origin/<branch> either way. `--merge` reconciles the",
			"divergence with a merge commit (file-level: conflicting paths are refused); `got rebase`",
			"replays your commits onto the recorded tip instead. Either result is publishable.",
			"",
			"Nothing is transferred when the clone already holds that snapshot: it prints",
			"`Already up to date.`",
		},
		flags: []string{
			`--repo PATH          path inside the working copy (default ".")`,
			`--pointer PATH       update from this pointer file instead of the origin`,
			`--magnet URI         update from this magnet link`,
			`--packed gotp1:…     update from this packed link`,
			`--torrent PATH       update from this .torrent file`,
			`--id got1…           update from this repository ID, resolved through the DHT`,
			`--follow             follow the newest publication of the origin repository`,
			`--merge              merge the snapshot into a diverged branch instead of refusing it`,
			`--timeout DURATION   bound on discovery and transfer (default 5m)`,
			`--bootstrap NODES    comma-separated DHT nodes to start from`,
			`--peer ADDRS         comma-separated peer addresses to dial directly`,
			`--offline            forbid network discovery; use only hints and the cache`,
			trackerFlagsHelp,
			daemonFlagsHelp,
		},
	},
	"push": {
		summary: "push commits to a got repository through the daemon's receive-pack",
		usage: []string{
			"got push [--] [<repository> [<refspec>…]]",
		},
		notes: []string{
			"Runs `git push` with the got remote helper in front of it, so a push to a `got::` remote",
			"rides the daemon's authenticated receive-pack: the daemon checks the update against the",
			"push policy, commits it atomically, publishes the next sequence, and seeds it right away.",
			"The pointer at the recorded location is rewritten, so consumers holding it see the push.",
			"",
			"Everything else is canonical git — refspecs, --force, upstream setup and progress behave",
			"exactly as `git push` documents them. The push target is the repository's own pointer",
			"file, `got::<git-dir>/got/pointer.json`, which `got clone` records as `origin`.",
			"",
			"A push needs the daemon that holds the signing key: the local one for the repository,",
			"or a remote daemon with administrator credentials (GOT_REMOTE_CA, GOT_REMOTE_USER,",
			"GOT_DAEMON_PASSWORD). Deletes, non-fast-forward updates and unpublished refs are denied",
			"by the default push policy (plan/daemon.md §12).",
		},
		flags: []string{
			"All other arguments are passed through to `git push` unchanged.",
		},
	},
	"add": {
		summary: "stage changes (all of them by default)",
		usage: []string{
			"got add [--repo PATH] [--] PATH...",
		},
		notes: []string{
			"With no path, everything that differs from HEAD is staged, deletions included. Paths are",
			"repository relative, or relative to the current directory when run from a subdirectory.",
			"-A and --all say the same thing, for the benefit of `git add -A` muscle memory.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-A, --all            stage every change, which is already the default`,
		},
	},
	"status": {
		summary: "report what differs from HEAD",
		usage: []string{
			"got status [--repo PATH]",
		},
		notes: []string{
			"One line per path, in git's two-column form: the index state, the worktree state, and a",
			"short reason. A clean tree says so instead of printing nothing, because silence reads",
			"like a failure.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
		},
	},
	"commit": {
		summary: "record the staged tree",
		usage: []string{
			`got commit -m MESSAGE [--repo PATH] [-a] [--amend] [--allow-empty] [--author "Name <email>"]`,
		},
		notes: []string{
			"Writes the index as a commit and prints its hash. The author comes from --author, then",
			"the repository config written by `got init --user`, then the environment; the commit",
			"fails rather than inventing an identity.",
			"",
			"-a stages tracked changes first, --amend replaces HEAD instead of adding a commit.",
		},
		flags: []string{
			`-m MESSAGE           commit message`,
			`--repo PATH          path inside the repository (default ".")`,
			`-a                   stage tracked changes first`,
			`--amend              replace the commit HEAD points at`,
			`--allow-empty        record a commit that changes nothing`,
			`--author "Name <email>"  identity to attribute the commit to`,
		},
	},
	"log": {
		summary: "print history, newest first",
		usage: []string{
			"got log [--repo PATH] [-n N] [--oneline]",
		},
		notes: []string{
			"Prints the commits reachable from HEAD. --oneline is the abbreviated hash and subject,",
			"the shape a script or a branch listing wants.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-n N                 number of commits to print (default 10)`,
			`--oneline            one line per commit`,
		},
	},
	"diff": {
		summary: "unified diff of the worktree, the index, or two revisions",
		usage: []string{
			"got diff [--repo PATH] [--cached] [FROM TO]",
		},
		notes: []string{
			"No revision diffs the worktree against the index; --cached diffs the index against HEAD;",
			"one revision diffs it against the worktree, two compare history. Output is a unified",
			"patch canonical git applies.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`--cached             diff the index against HEAD, like git diff --cached`,
			`--staged             same as --cached, the spelling a newer git user expects`,
		},
	},
	"show": {
		summary: "print one commit and its patch",
		usage: []string{
			"got show [--repo PATH] [REV]",
		},
		notes: []string{
			"Prints the commit header, the message and the patch against its parent. REV defaults",
			"to HEAD and accepts anything git resolves: a hash, a branch, a tag, HEAD~1.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
		},
	},
	"branch": {
		summary: "list, create or delete a branch",
		usage: []string{
			"got branch [--repo PATH] [-d] [NAME]",
		},
		notes: []string{
			"No NAME lists branches, with the current one marked by * and its commit abbreviated.",
			"NAME creates it at HEAD, -d deletes it.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-d                   delete the named branch`,
		},
	},
	"checkout": {
		summary: "switch the worktree and HEAD",
		usage: []string{
			"got checkout [--repo PATH] [-b|-c] [-f] NAME",
		},
		notes: []string{
			"A name that is a branch switches to it; -b (or -c) creates it first; any other name is",
			"resolved as a revision and detaches HEAD. Local changes are refused unless -f, which",
			"discards them.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-b, -c               create the branch first`,
			`-f                   discard local changes`,
		},
	},
	"switch": {
		summary: "switch the worktree and HEAD, spelled the newer git way",
		usage: []string{
			"got switch [--repo PATH] [-c] [-f] NAME",
		},
		notes: []string{
			"The same operation as `got checkout`, under the name `git switch` introduced. -c creates",
			"the branch.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-c                   create the branch first`,
			`-f                   discard local changes`,
		},
	},
	"tag": {
		summary: "list, create or delete a tag",
		usage: []string{
			"got tag [--repo PATH] [-m MESSAGE] [-d] [NAME]",
		},
		notes: []string{
			"No NAME lists tags; an annotated tag prints its subject and a lightweight one its name.",
			"NAME tags HEAD, annotated when -m is given — the form `got publish` records in the",
			"snapshot manifest.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
			`-m MESSAGE           annotate the tag with this message`,
			`-d                   delete the named tag`,
		},
	},
	"merge": {
		summary: "merge a ref into the current branch",
		usage: []string{
			"got merge [--repo PATH] REF",
		},
		notes: []string{
			"A fast-forwardable ref moves the branch without a commit, like `git merge --ff-only`.",
			"A ref the branch has already contained prints `Already up to date.`",
			"",
			"Diverged histories are merged with a merge commit built from a three-way tree merge.",
			"The merge is file-level: got compares content addresses, so a path both sides changed",
			"differently is a conflict, refused before the branch or the worktree moves — resolve",
			"by taking one side with git when it is installed, or replay your side with 'got rebase'.",
			"The worktree must have no uncommitted tracked changes (untracked files are fine).",
			"",
			"For a fork tracking its upstream: `got pull` records the snapshot tip at",
			"refs/remotes/origin/<branch> even when it refuses to move the branch, so the usual",
			"reconciliation is `got pull --merge` or `got rebase` from the clone, not a bare ref.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
		},
	},
	"rebase": {
		summary: "replay this branch's commits onto an upstream ref",
		usage: []string{
			"got rebase [--repo PATH] [UPSTREAM]",
		},
		notes: []string{
			"Rewrites the branch onto UPSTREAM, preserving every replayed commit's author and",
			"message; the committer is the current identity. With no argument the upstream is",
			"refs/remotes/origin/<branch>, which `got pull` records even when it refuses a diverged",
			"branch — so the fork workflow is: commit your work, `got pull` (refused), `got rebase`.",
			"",
			"Merge commits in the replayed range are not re-created: replaying their surviving",
			"sides linearises the branch. A commit whose change upstream already has is skipped.",
			"A conflicting commit stops the rebase with the path named; the branch and worktree",
			"stay exactly where they were, because the replay happens in memory.",
			"",
			"A rebase rewrites published history: clones of the branch before the rewrite cannot",
			"fast-forward to it and will need `got pull --merge` or a re-clone. `got publish`",
			"warns when a snapshot moves a ref without a fast-forward for this reason.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
		},
	},
	"remote": {
		summary: "list, add or remove a remote",
		usage: []string{
			"got remote [--repo PATH]",
			"got remote [--repo PATH] add NAME URL",
			"got remote [--repo PATH] remove NAME",
		},
		notes: []string{
			"Prints NAME and URL tab separated. The URLs are ordinary git remotes, so a repository",
			"`got` publishes can still have an https origin.",
		},
		flags: []string{
			`--repo PATH          path inside the repository (default ".")`,
		},
	},
	"version": {
		summary: "print the build version",
		usage: []string{
			"got version",
		},
		notes: []string{
			"A tagged build reports the tag; a working copy reports the nearest tag plus a dirty",
			"marker, so a bug report can name the code it came from.",
		},
	},
	"help": {
		summary: "this text, or one command's help",
		usage: []string{
			"got help [COMMAND]",
			"got COMMAND --help",
		},
		notes: []string{
			"With no argument, the list of commands. With a command name, that command's synopsis,",
			"notes and flags — the same text `got COMMAND --help` prints.",
		},
	},
}

// errUnknownTopic is returned for `got help NOSUCH`.
func errUnknownTopic(topic string) error {
	return fmt.Errorf("no help topic for %q; run `got help` for the command list", topic)
}

// runHelp implements `got help [COMMAND]`.
func runHelp(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stdout, usage)
		return nil
	}
	if len(args) > 1 {
		return fmt.Errorf("help takes at most one command name, got %d", len(args))
	}
	if err := printCommandHelp(os.Stdout, args[0]); err != nil {
		return err
	}
	return nil
}

// printCommandHelp writes one command's help topic.
func printCommandHelp(w io.Writer, command string) error {
	entry, ok := helpTopics[command]
	if !ok {
		return errUnknownTopic(command)
	}
	fmt.Fprintf(w, "got %s — %s\n\nUsage:\n", command, entry.summary)
	for _, line := range entry.usage {
		fmt.Fprintf(w, "  %s\n", line)
	}
	fmt.Fprintln(w)
	for _, paragraph := range entry.notes {
		if paragraph == "" {
			fmt.Fprintln(w)
			continue
		}
		fmt.Fprintf(w, "%s\n", paragraph)
	}
	if len(entry.flags) > 0 {
		fmt.Fprint(w, "\nFlags:\n")
		for _, flag := range entry.flags {
			fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(flag, "\n", "\n  "))
		}
	}
	fmt.Fprint(w, "\nDiagnostics (place before COMMAND):\n  -v / --verbose  info; repeat for -vv debug or -vvv trace\n")
	return nil
}

// wantsHelp reports whether the arguments ask for help rather than for work.
// Everything before a "--" counts: `got commit -m --help` is a mistake worth
// answering with help, and `got diff -- --help` is a path.
func wantsHelp(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}

// errorfNoSuchCommand is the shared failure for an unknown command, with a hint
// that costs one line and saves a user a guess.
func errorfNoSuchCommand(command string) error {
	return fmt.Errorf("unknown command %q; run `got help` for the command list", command)
}
