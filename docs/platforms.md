# Platform support

`got` and `git-remote-got` target **macOS, Linux and Windows** on **amd64 and arm64**. This page
records what is verified where, and which behaviour genuinely differs between platforms. Everything
here is checked by the build itself, so the table cannot drift from the code silently: `make cross`
fails if any target stops compiling, and `make check` runs it.

## Target matrix and test status

Legend: **build** = `make cross` compiles both binaries for the target with `CGO_ENABLED=0`;
**unit** = the full `go test ./...` suite; **e2e** = `make e2e` (real `git` against loopback
torrents); **vet** = `go vet` including the `e2e`-tagged sources.

| target | build | vet | unit | e2e | where |
| --- | --- | --- | --- | --- | --- |
| darwin/arm64 | green | green | green | green | developer machine, `make check` / `make e2e` |
| darwin/amd64 | green | green | not run | not run | cross-compiled only; no runner in CI |
| linux/amd64 | green | green | green | green | CI `ubuntu-latest`, `make check` / `make e2e` |
| linux/arm64 | green | green | green except one DHT test, see [Known gaps](#known-gaps) | not run | run in a `golang:1.27` linux/arm64 container (docker on Apple silicon), loopback-only |
| windows/amd64 | green | green | green | not run | CI `windows-latest` job (`go build`, `go vet`, `go test`) |
| windows/arm64 | green | green | not run | not run | cross-compiled only; no runner in CI |

"Not run" is honest status, not a claim. A `GOOS`/`GOARCH` that differs from the host is normally
only *compiled* (and type-checked, tests included, through `go vet`), because execution needs a
matching kernel. The one exception is `linux/arm64`, which was executed through a Docker container on
Apple silicon — the same kernel family, a different architecture. Everything marked "not run" is a
target nobody has executed yet.

The e2e suite is deliberately unix-only for now: it prepends a temporary `bin` directory to `PATH`,
runs `git clone got::…` and asserts on POSIX-style process behaviour. Running it on Windows is open
work (see [Known gaps](#known-gaps)).

## What is platform-specific

Only two behaviours have no portable Go equivalent, and both sit behind build tags. There is no
other OS-specific file in the tree, and no shell is invoked by the produced binaries.

| behaviour | unix | Windows | files |
| --- | --- | --- | --- |
| exclusive cache lock (one remote helper per clone) | `flock(2)`, `LOCK_EX` | `LockFileEx`, one-byte record lock | `internal/fetch/lock_unix.go`, `lock_windows.go` |
| repository key permission gate (refuse group/other-readable) | `os.FileMode.Perm() & 0o077` | no-op, see below | `internal/identity/perm_unix.go`, `perm_windows.go` |

Shared code stays in `internal/fetch/lock.go` (opens the file, calls the tagged primitive), so the
two platforms cannot diverge in anything but the lock call itself. `TestLockRepoSerializes`
(`internal/fetch/lock_test.go`) is untagged and runs on every platform, so both backends are
exercised by whichever OS executes it.

## Windows behaviour that differs

These are real differences in what the platform can express, not bugs to be fixed:

- **File modes are not enforceable.** `os.Stat` reports `0666` for any writable file and `0444` for
  a read-only one, so there is no `0600` to check and `identity.LoadFile` cannot refuse a
  group-readable key the way it does on unix. Confidentiality of the key is an NTFS ACL property,
  which `os.FileMode` does not carry; `got` still writes the key with `0o600` and places it inside
  the repository state directory. The unix-only assertions live in `*_unix_test.go` files
  (`internal/identity/perm_unix_test.go`, `internal/publish/publish_perm_unix_test.go`).
- **No executable bit.** `internal/gitlocal` reads the mode from the worktree when it computes a
  diff, so a mode-only change is not reported on Windows. This matches canonical `git`, which needs
  `core.filemode=false` on Windows for the same reason.
- **Symlinks need a privilege.** `TestIngestRejectsSymlink` creates a link to prove the ingest path
  rejects one; without Developer Mode or an elevated token that creation fails, and the test skips
  with the reason instead of passing silently. Artifacts still reject symlinks at ingest.
- **Signals.** `os.Interrupt` is what Windows delivers (Ctrl+C); `syscall.SIGTERM` is referenced for
  parity but never raised there, so shutdown on Windows is the interrupt path.
- **A file that is still open cannot be deleted.** Unix unlinks an open file happily, so a peer that
  was never closed goes unnoticed; Windows refuses with a sharing violation, which shows up as a
  `TempDir RemoveAll cleanup` failure rather than as a leak. Every code path that opens a cache peer
  therefore closes it before returning: `fetch.Result.Close` releases the peer a fetch leaves
  serving, and `fetch.CloseSource` releases the peer and socket a discovery-backed resolver opened.
  A long-running command (`got serve`, `got seed`) is the deliberate exception and holds its peer
  for as long as it runs.
- **Release archive is a `.zip`** containing `got.exe` and `git-remote-got.exe`. The `.exe`
  extension is required: git finds the remote helper through `PATHEXT`, so an extensionless
  `git-remote-got` would never be executed. Unix targets ship `.tar.gz` with the bare names.

## Requirements per platform

- **Go ≥ 1.27** (declared in `go.mod`) to build; no C toolchain — every target builds with
  `CGO_ENABLED=0`, which is what `make cross` and the release workflow use.
- **git ≥ 2.40** (`internal/gitx.MinVersion`) is a *test and interop* requirement, not a runtime
  one: `got` runs its whole local vocabulary and `got clone` with no git on `PATH`. The one
  path that stays canonical-only is `upload-pack`, i.e. serving `git clone got://` to a third party.
- Nothing else: no shell, no `bash`, no unix socket, no `/tmp` assumption — temporary files come from
  `os.MkdirTemp`/`t.TempDir()`, and every path is `filepath.Join`ed.

## Verifying locally

```sh
make cross        # compiles darwin/linux/windows on amd64+arm64, then vets windows (tests included)
make check        # vet + lint + license + unit tests + cross (the gate)
make e2e          # real git over local torrents (CI runs it on macOS, Ubuntu and Windows)
```

On a non-Windows host, `make cross` is the strongest local statement about Windows: it compiles the
Windows-only files and type-checks every Windows test file. Executing them requires the CI
`windows-latest` job.

A foreign-`GOARCH` Linux run is possible without a Linux machine, because Docker emulates the
architecture rather than the OS:

```sh
docker run --rm -e GOPATH=/gomod -e GOCACHE=/gomod/cache -e GOTOOLCHAIN=auto \
  -v gotmodcache:/gomod -v "$PWD":/src:ro -w /src golang:1.27 go test ./... -count=1
```

That is how the `linux/arm64` row above was measured.

## Known gaps

- **One DHT test fails inside a Linux container.** In the `linux/arm64` container above,
  `internal/dhtx` reports:

  ```
  --- FAIL: TestResolveRejectsEquivocalItem (2.03s)
      resolve_test.go:262: put equivocal item: no dht node reachable: no dht node answered a put for got1…
  [WRN github.com/anacrolix/dht/v2/exts/getput] msg="error putting to [::ffff:127.0.0.1]:48369 …
      KRPC error 302: sequence number less than current"
  ```

  Reproducible with `-count=3` both with the container's network and with `--network none`; the same
  test passes on macOS and in the project's `ubuntu-latest` CI job, so the trigger is the container's
  network namespace and timing, not the host OS. It is the BEP-44 *put* path (`getput.Put` inside
  `internal/dhtx.Node.Put`) refusing the equivocal item the fixture wants stored, which is a defect in
  the DHT publish path, not a platform support gap: `got publish` on Linux CI (the supported Linux
  target) is green, `Peers` and the other DHT paths pass under loopback-only networking, and every
  other package is green in that container.
- **e2e on Windows is not wired up.** The suite rewrites `PATH` and shells out to `git`; making it
  platform-neutral is follow-up work. Windows coverage today is build + vet + unit tests.
- **No native linux/arm64, darwin/amd64 or windows/arm64 runner.** Those targets are proven to
  compile, nothing more.
- **`got diff` mode changes** are invisible on Windows (see above); a documented consequence of the
  platform, not an unimplemented feature.
