# Clone and update a publication

Use this guide after a publisher sends you a complete `share gotp1:` line. Copy only the `gotp1:`
token, without the word `share`, truncation, or an ellipsis.

## 1. Clone

```sh
got clone 'gotp1:…'
```

Like `git clone`, got chooses the destination when you omit it: the canonical `got1` repository ID.
The command prints that directory in its `Cloning into 'got1…'` line. This avoids using a display
name, pointer filename, or snapshot filename as an untrusted path. To choose your own destination,
append it explicitly: `got clone 'gotp1:…' consumer`.

The initial checkout is exactly the signed publication pinned by the link. Its `origin` includes a
`follow:` marker so later updates can discover a newer sequence and fall back to the original pin.

## 2. Enter and inspect the checkout

Change to the repository-ID directory printed by clone (or your explicit destination), then run:

```sh
got remote
got log --oneline -1
```

With Git installed, `git status`, `git log`, and `git fsck --strict` work too. No publisher private
key is transferred, so this checkout cannot publish over the publisher's identity.

## 3. Pull later publications

```sh
got pull
```

`Already up to date.` is a successful no-op. If your local commits and the publisher have diverged,
`got pull` records the new origin tip without discarding your work. Choose one reconciliation:

```sh
got rebase
# Or retain both histories instead:
got pull --merge
```

Rebase preserves authors and messages but creates new local commit IDs. Neither option grants write
permission for the upstream repository.

## 4. Monitor or re-seed verified content

Clone and pull register the verified cache with your local daemon. Useful checks are:

```sh
got daemon status
got daemon statistics
got daemon jobs list
got cache info
```

Zero peers while idle is healthy. `got seed` explicitly serves everything in the selected cache;
Ctrl-C hands that work to the daemon. If no peer is reachable, ask the publisher to run `got serve`
and send a fresh share line. Advanced peer, discovery, and tracker overrides are documented in the
[publishing guide](../seeding.md).
