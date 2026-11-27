# `got` — Git Over Torrent

Signed, immutable, read-only Git snapshot distribution over BitTorrent. Publish a public Git
repository once, and everyone else clones it from peers instead of a central server.

```
publisher:  export refs → bundle → verify → torrent artifact → sign snapshot → seed → pointer
consumer:   resolve pointer → verify signature → download artifact → verify → mirror → upload-pack
```

## Status

Early: the vertical slice is implemented and tested end-to-end over loopback torrents (see
[`docs/plan.md`](docs/plan.md)). Public-swarm/DHT interoperability is not yet proven; the
loopback tests are deterministic and do not exercise real-world NAT or third-party clients.

## Install

From the module path (no checkout needed):

```sh
# Go 1.16+; installs into $(go env GOBIN), else $(go env GOPATH)/bin
go install github.com/pijalu/gittorent/cmd/got@latest
go install github.com/pijalu/gittorent/cmd/git-remote-got@latest
```

From a checkout:

```sh
make install     # installs and stamps `got` and `git-remote-got` into $(go env GOBIN), else $(go env GOPATH)/bin
```

`got version` prints the build version: the value stamped by `make install`, else the module
version embedded by `go install module@version`, else `devel` for a plain source build.

Requires Go and canonical `git` on `PATH` (`got` shells out to `git` for all Git semantics and
never reimplements object or pack handling).

## Usage

```
got - Git Over Torrent

Usage:
  got init    [--repo PATH]                       create the repository signing key
  got publish [--repo PATH] [--pointer PATH]      publish a snapshot and seed it
              [--listen ADDR]
  got serve   [--repo PATH] [--pointer PATH]      re-seed the last publication
              [--listen ADDR]
  got resolve --pointer PATH [--id REPOSITORY]    verify and print the current snapshot
  got clone   --pointer PATH [--] DIRECTORY       clone through the got remote helper
  got version                                     print the build version
```

Typical publish, then clone from another machine:

```sh
cd myrepo && got init && got publish --pointer /srv/got/myrepo.json
got clone --pointer /srv/got/myrepo.json myrepo-copy
```

## Security model

Every consumer verifies, in order: Ed25519 signature → repository/format → sequence
monotonicity → artifact info-hash and sha256/size → `git bundle verify` → applied refs equal
the signed refs map. Rollback and equal-sequence conflicts are fatal. Publishing is
read-only by design: `git push` fails with an explicit error.

Torrents leak peer IP addresses and offer no access control — treat a published repository as
public. Unsupported inputs are refused loudly: SHA-256 repositories, shallow/partial
repositories, alternates, symlinks in artifacts, LFS payloads, oversized metainfo.

## Documentation

- [`docs/plan.md`](docs/plan.md) — normative decisions, contracts, milestones.
- [`docs/feasibility.md`](docs/feasibility.md) — evidence-backed spec (research output).
- [`docs/licensing.md`](docs/licensing.md) — license audit of every dependency.
- [`AGENTS.md`](AGENTS.md) — ground rules and conventions for changing the code.

## License

Copyright (C) 2026 Pierre Poissinger.

`got` is free software: you can redistribute it and/or modify it under the terms of the
**GNU General Public License, version 3 or (at your option) any later version**
(`GPL-3.0-or-later`). See [`LICENSE`](LICENSE) for the full text, and
[`docs/licensing.md`](docs/licensing.md) for the dependency-license audit.

This program is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY;
without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.
