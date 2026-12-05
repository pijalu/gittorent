# Troubleshooting

Start with the symptom below. Commands run inside the relevant checkout unless they inspect the
cache or daemon. The [command reference](reference.md) links to authoritative flag help; the
[publishing guide](seeding.md) covers explicit network and daemon controls.

## A command cannot find the repository

Enter the checkout or one of its subdirectories, then retry. Use `--repo PATH` only when deliberately
operating on a checkout from elsewhere. `got clone` prints its inferred `got1` destination; use that
full directory rather than the shortened `got1…` notation shown in documentation.

## Committing asks for an identity

Set `user.name` and `user.email` in repository-local or global Git config. got resolves each value
from an explicit author, `GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL`, local config, then global config.
`got init --user "Name <email>"` is an optional local override, not a requirement for every clone.

## A packed link is invalid

Ask the publisher for the complete current `share gotp1:` line. Copy only the unchanged `gotp1:`
token into `got clone`; do not include the word `share`, truncate the token, or paste the documentary
ellipsis `…`. Use the same token when inspecting it with `got resolve --packed`.

## Clone or pull cannot find peers

Keep the publisher's foreground `got publish` process running, or ask the publisher to run `got serve`
and send a fresh share line. Check that the printed seeder address is reachable from the consumer.
A loopback address works only on the same machine. For an isolated direct test, advanced
`--peer HOST:PORT`, `--listen`, `--offline`, and `--no-tracker` controls are documented in the
[publishing guide](seeding.md).

A bare `got1` identity or a peer-less magnet needs discovery. Do not use `--offline` unless the
locator and cache already contain all required routing information. No locator can retrieve bytes
when nobody reachable seeds them.

## Pull reports divergence

The fetched tip is recorded under `refs/remotes/origin/`; local commits remain intact. Run `got
rebase` to replay local commits, or `got pull --merge` to retain both histories. Rebase creates new
local commit IDs. Neither remedy grants publish permission for the upstream repository.

## Push is refused

A read-only refusal is expected for a consumer without the publisher's ML-DSA-87 private key.
Authenticated push requires Git 2.40+ on both ends and a running publisher daemon registered with the
key-holding source. Follow the [authenticated push guide](quickstart/push.md); do not run `got init`
in a consumer to bypass authentication, because that creates a different repository identity.

A `follow:` origin is for reading. An authorized second publisher checkout needs the repository's
own `got::/absolute/path/pointer.json` push remote. Deletes and non-fast-forward updates are denied by
default.

## Need connection or daemon-start detail

Run the same command with `-v` for activity, `-vv` for endpoints and daemon lifecycle detail, or `-vvv`
for trace output:

```sh
got -vv daemon start
got -vv daemon status
got -vvv clone 'gotp1:…'
```

Use the complete current share token in the last command. A debug start prints the detached child's PID
and startup-log path; the child inherits the selected level. Git remote helpers inherit it too. Normal
stdout stays machine/consumer readable; diagnostics use stderr. Passwords, Basic credentials,
authorization headers, and private keys must never be logged. `GOT_DEBUG=1` is still accepted for
library debug output when no explicit verbosity is selected.

## The daemon or cache looks idle

Run:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
```

A running daemon with the expected repository and at least one torrent is the basic healthy state.
`no jobs` means no background work is pending. Zero peers is normal while idle. Verified upload bytes
rise when another peer fetches content. `cached true` from `got resolve` means a verified local copy
answered; it does not prove that a remote publisher is online.

Run `got serve` in the publisher checkout to re-seed recorded publications, or `got seed` to serve
the whole selected cache. `got daemon stop` deliberately stops daemon seeding. Preview retention with
`got cache prune --keep 2 --dry-run` before removing the dry-run flag.

## Verify a completed clone

With Git installed, these checks inspect the checkout rather than merely trusting a successful
transfer message:

```sh
git status
git rev-parse HEAD
git fsck --strict --no-dangling --no-progress
```

For deeper protocol and security failures, see [Concepts and security](concepts.md#security-model),
[Git interoperability](git.md), and the [production support boundaries](production-readiness.md).
