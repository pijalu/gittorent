# Create a new repository

Use this path when starting a public project from scratch. These commands need `got`, but not a
`git` executable. Run them in order from an empty project directory.

## 1. Create the checkout

```sh
mkdir demo
cd demo
got init
```

`got init` creates an ordinary `.git` repository and got's signing keys. Its `repository got1…`
line is the public repository identity. The private key stays under `.git/got/keys/`; back it up
privately and never commit or share it.

A commit uses `user.name` and `user.email` from repository-local or global Git config. If Git has
never been configured on this machine, set your normal global identity once:

```sh
git config --global user.name "Your Name"
git config --global user.email "you@example.com"
```

That setup command needs Git; the repository workflow below does not. `got init --user` and
`got commit --author` are optional overrides, not routine requirements.

## 2. Add and commit a file

```sh
printf '# My public project\n' > README.md
got add README.md
got commit -m "first commit"
```

The commit ID identifies this exact revision. `got status`, `got log --oneline`, and `got diff`
work in the same current directory.

## 3. Publish and share

```sh
got publish
```

Leave this foreground process running while the first consumer clones. It verifies the Git objects,
signs snapshot sequence 1, writes `.git/got/pointer.json`, prints a `share gotp1:` line, and starts
seeding. On Ctrl-C, the automatically started daemon takes over availability.

Send the complete `share gotp1:` line to the consumer. They copy only its `gotp1:` token into
[the clone guide](consumer.md). The link pins this publication; the clone records an origin that can
follow later sequences. Do not send private keys or daemon credentials.

For another change, run `got add`, `got commit`, and `got publish` again from this directory. Use
`got daemon status` and `got daemon statistics` in a second terminal to inspect seeding. The
[publishing guide](../seeding.md) covers listeners, discovery, pointer overrides, recovery, and
troubleshooting when the defaults are not sufficient.
