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

## Focused guides

- [Create a new repository](quickstart/new-repository.md)
- [Publish an existing Git repository](quickstart/existing-git.md)
- [Clone and update](quickstart/consumer.md)
- [Authenticated push](quickstart/push.md)
- [Publishing, discovery, and seeding](seeding.md)
- [Plain Git interoperability](git.md)
- [Troubleshooting](troubleshooting.md)
