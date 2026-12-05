# Command reference

Commands are grouped by task, in the style of the Git documentation. Each dispatched command has one
index entry. Ordinary commands discover the current repository from the working directory. Repository,
identity, discovery, and daemon overrides belong only in workflows that need them. Run the help command
for authoritative flags.

## Setup and creation

| Command | Purpose |
| --- | --- |
| `got init [--branch NAME] [--bare]` | Create a checkout or add got's signing identity to an existing one. An optional local identity override is available but not required. |
| `got clone LOCATOR [DIRECTORY]` | Clone a packed link, magnet, pointer, torrent, or repository ID. Omit DIRECTORY to infer the validated `got1` ID; locator flags select explicit input forms. |

## Local changes

| Command | Purpose |
| --- | --- |
| `got add [PATH…]` | Stage paths, or all changes when no path is given. |
| `got status` | Show staged, unstaged, and untracked changes. |
| `got commit -m MESSAGE` | Record a commit using explicit, environment, local, then global identity. |
| `got diff [--cached]` | Show unstaged or staged changes. |
| `got show [REVISION]` | Show a commit and its patch. |
| `got log [--oneline] [-n N]` | Read commit history. |
| `got branch [NAME]` | List or create branches; the deletion flag removes one. |
| `got checkout [-b] NAME` | Switch or create a branch. |
| `got switch [-c] NAME` | Switch branches with the Git-style spelling. |
| `got merge REF` | Fast-forward when possible; otherwise create a file-level three-way merge. |
| `got rebase [UPSTREAM]` | Replay local commits onto an upstream or recorded origin tip. |
| `got tag [-m MESSAGE] NAME` | Create a lightweight or annotated tag; the deletion flag removes one. |
| `got remote [add|remove]` | List remotes or manage a named remote. |

## Sharing and updating

| Command | Purpose |
| --- | --- |
| `got publish` | Sign the next snapshot, write the pointer, and seed in the foreground. |
| `got serve` | Re-seed recorded publications without creating a new sequence. |
| `got pull [--follow] [--merge]` | Verify and integrate a publication selected by origin or an explicit locator. |
| `got push origin BRANCH` | Push through the authenticated publisher daemon; requires Git on both ends. |
| `got seed` | Serve every verified publication in the selected cache. |

## Daemon and cache operations

| Command | Purpose |
| --- | --- |
| `got daemon COMMAND` | Manage the daemon with `start`, `stop`, `status`, or `statistics`; manage sources with `repo add`, `list`, `show`, `remove`, or `rescan`; manage work with `jobs list`, `show`, `cancel`, or `watch`. |
| `got cache info \| prune` | Inspect verified mirrors and artifacts, or preview and apply retention with a keep count and dry-run control. |

## Inspection and diagnostics

| Command | Purpose |
| --- | --- |
| `got resolve LOCATOR` | Inspect a packed, magnet, pointer, torrent, or repository-ID publication without changing a checkout. |
| `got version` | Print the build version. |
| `got help [COMMAND]` | List commands or show one command's complete help. |

## Diagnostic verbosity

Diagnostics go to stderr and default to errors and warnings. Repetition increases detail without changing the command's normal stdout:

| Invocation | Level | Additional detail |
| --- | --- | --- |
| `got -v COMMAND` | info | Daemon connection/start activity and fetch start/completion. |
| `got -vv COMMAND` | debug | Local endpoints, daemon readiness/PIDs, startup-log path, and verified snapshot metadata. |
| `got -vvv COMMAND` | trace | Fine-grained source and RPC-client activity, plus library debug detail. |

`--verbose` is equivalent to `-v`; repeat either form, or combine them, to increase the level. Global
forms before the command work everywhere, including `got -vv push origin main`. Commands with their own
flag parser also accept trailing forms such as `got daemon status -v`. For `got push`, put got's flags
before `push`: arguments after it belong to canonical Git.

Detached daemon children and Git remote helpers inherit the selected level. `GOT_DEBUG=1` remains a
compatibility switch for library debug logging when no verbosity flag is selected. Logs never
intentionally include passwords, authorization headers, private keys, or Basic credentials.

## Focused guides

- [Create a new repository](quickstart/new-repository.md)
- [Publish an existing Git repository](quickstart/existing-git.md)
- [Clone and update](quickstart/consumer.md)
- [Authenticated push](quickstart/push.md)
- [Publishing, discovery, and seeding](seeding.md)
- [Plain Git interoperability](git.md)
- [Troubleshooting](troubleshooting.md)
