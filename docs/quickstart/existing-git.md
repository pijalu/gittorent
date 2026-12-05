# Publish an existing Git repository

Keep your existing checkout, history, branches, tags, remotes, and Git workflow. `got` adds signed
publication state; it does not replace the repository with another format.

## 1. Open an existing checkout

```sh
cd existing-checkout
```

To create a realistic practice checkout with Git first, use this setup instead:

```sh
git init -b trunk existing-checkout
cd existing-checkout
printf '# Public project\n' > README.md
git add README.md
git commit -m "initial Git commit"
```

## 2. Add got without replacing Git

```sh
got init
```

`got init` is additive and idempotent: running it again reuses the repository identity. It does not
rewrite refs, replace `.git/config`, clean the worktree, or create a commit. Your normal local or
global Git identity continues to supply later commit authorship.

Back up `.git/got/keys/` privately. The `got1` repository ID is safe to share; the ML-DSA-87 private
key is not.

## 3. Continue using Git, then publish

```sh
printf '\nPublic release notes.\n' >> README.md
git add .
git commit -m "prepare public release"
got publish
```

Leave `got publish` running while a consumer clones. It publishes the allowed `refs/heads/*` and
`refs/tags/*`, signs the snapshot, writes `.git/got/pointer.json`, and seeds in the foreground. The
default branch, other branches, and annotated tags remain ordinary Git refs. Ctrl-C hands seeding to
the publisher daemon.

For later updates, use Git exactly as usual and run `got publish` again. Existing consumers can pull
the new sequence; new consumers need the current `share gotp1:` line.

## 4. Clone and update with canonical Git

On the same machine or shared filesystem, the default pointer provides a direct `got::` remote:

```sh
git clone 'got::/absolute/path/to/existing-checkout/.git/got/pointer.json' consumer
cd consumer
git fetch origin
git pull --ff-only
git fsck --strict
```

Between machines, prefer the publisher's complete `share gotp1:` line and use
[`got clone`](consumer.md); a pointer file contains machine-local paths. A got clone is also an
ordinary Git repository, so `git fetch`, `git pull`, `git log`, and `git fsck` work after cloning.

A consumer has no publisher signing key. Anonymous reads are public; writes are accepted only by the
publisher's authenticated daemon. If you maintain another authorized checkout, follow the
[authenticated push guide](push.md). Do not run `got init` in a consumer to bypass that boundary—it
creates a separate fork identity.

See [Git interoperability](../git.md) for remote syntax and environment controls, and the
[publishing guide](../seeding.md) for advanced listener, discovery, and cache settings.
