# Quick start

Choose the task that matches what you already have. Each guide is short and self-contained;
ordinary commands run from the repository's current working directory.

## Start publishing

| Task | Destination |
| --- | --- |
| Create a repository and make a first commit without Git | [Create a new repository](quickstart/new-repository.md) |
| Share a repository you already maintain with Git | [Publish an existing Git repository](quickstart/existing-git.md) |
| Publish updates through an authenticated `got push` | [Push from a publisher checkout](quickstart/push.md) |

## Read or mirror a publication

| Task | Destination |
| --- | --- |
| Clone a `share gotp1:` link and follow later updates | [Clone and update](quickstart/consumer.md) |
| Keep using canonical `git clone`, `fetch`, and `pull` | [Git interoperability](git.md) |

## Get help

| Task | Destination |
| --- | --- |
| Fix identity, sharing, pull, push, daemon, or cache problems | [Troubleshooting](troubleshooting.md) |

## Before you start

- Install both `got` and `git-remote-got` using the [installation instructions](../README.md#install).
- Publish **public repositories only**. Torrents expose peer addresses and provide no access control.
- `got` reads `user.name` and `user.email` from local or global Git config. Set an explicit identity
  only when you need to override that configuration.
- Keep the publisher's `.git/got/keys/` private. A `got1` repository ID is public; its signing key is not.

For a complete isolated publisher/consumer execution, including output and expected failures, see the
[recorded terminal examples](quickstart-transcript.md). Use the [command reference](reference.md)
when you already know the task and need exact syntax.
