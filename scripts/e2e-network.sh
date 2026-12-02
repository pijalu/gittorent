#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
#
# Cross-machine end-to-end check: publish a repository with `got publish`, then clone it
# back from a *different* network stack — a Linux container that reaches the publisher
# over the host's LAN address, not over loopback and not through a shared cache.
#
# It asserts the two things that make the tool usable on a real network:
#   1. the publisher listens on every interface and announces an address another machine
#      can dial (never 0.0.0.0, never 127.0.0.1);
#   2. a consumer with an empty cache downloads the snapshot over the wire and lands a
#      repository whose refs equal the publisher's, verified by `git fsck --strict`.
#
# Usage: scripts/e2e-network.sh [REPO_PATH]
#   REPO_PATH  repository to publish (default: the repository holding this script)
#
# Requirements: go, git, docker (any Linux image; defaults to golang:1.27).
# The publisher and the cloner use separate caches, so the download cannot be a cache hit.

set -eu

REPO_PATH=${1:-$(cd "$(dirname "$0")/.." && pwd)}
IMAGE=${GOT_E2E_IMAGE:-golang:1.27}
WORK=${GOT_E2E_WORK:-$(mktemp -d "${TMPDIR:-/tmp}/got-e2e.XXXXXX")}
GOARCH_TARGET=$(go env GOARCH)

note() { printf 'e2e: %s\n' "$*" >&2; }
fail() { note "FAIL: $*"; exit 1; }

cleanup() {
	if [ -n "${PUBPID:-}" ]; then kill "$PUBPID" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

note "work directory $WORK"
mkdir -p "$WORK/bin" "$WORK/pub" "$WORK/clone" "$WORK/torrent"

# --- build -------------------------------------------------------------------
note "building got and git-remote-got for the host and for linux/$GOARCH_TARGET"
(cd "$REPO_PATH" && go build -o "$WORK/bin/got" ./cmd/got \
	&& go build -o "$WORK/bin/git-remote-got" ./cmd/git-remote-got)
(cd "$REPO_PATH" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" go build -o "$WORK/linux/got" ./cmd/got \
	&& CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" go build -o "$WORK/linux/git-remote-got" ./cmd/git-remote-got)

# --- publish -----------------------------------------------------------------
note "publishing $REPO_PATH"
git clone --bare "$REPO_PATH" "$WORK/origin.git" >/dev/null 2>&1 || fail "bare clone"
# CI checkouts are detached-HEAD, so the bare clone can lack branches; give it one so
# publish resolves a normal HEAD instead of a tag-only fallback that git fsck rejects.
# Extra heads from a developer checkout are removed too: the publication follows what
# HEAD names plus the tags, and the ref comparison below holds the line. HEAD's hash
# is captured while the clone's symref is still intact — deleting the branch it
# names would leave HEAD dangling.
HEAD_OID=$(git -C "$WORK/origin.git" rev-parse HEAD) || fail "resolve HEAD"
for ref in $(git -C "$WORK/origin.git" for-each-ref --format='%(refname)' refs/heads); do
	[ "$ref" = refs/heads/main ] || git -C "$WORK/origin.git" update-ref -d "$ref"
done
git -C "$WORK/origin.git" update-ref refs/heads/main "$HEAD_OID" || fail "branch main"
git -C "$WORK/origin.git" symbolic-ref HEAD refs/heads/main || fail "HEAD symref"
"$WORK/bin/got" init --repo "$WORK/origin.git" --bare --user "e2e <e2e@example.invalid>" >/dev/null \
	|| fail "got init"
GOT_CACHE="$WORK/pubcache" "$WORK/bin/got" publish --repo "$WORK/origin.git" \
	--pointer "$WORK/pointer.json" --torrent "$WORK/repo.torrent" > "$WORK/pub.log" 2>&1 &
PUBPID=$!
i=0
while [ "$i" -lt 120 ]; do
	grep -q '^serving;' "$WORK/pub.log" 2>/dev/null && break
	i=$((i + 1))
	sleep 1
done
grep -q '^serving;' "$WORK/pub.log" || { cat "$WORK/pub.log"; fail "publish did not start"; }
sed -n '1,3p' "$WORK/pub.log" >&2

SHARE=$(sed -n 's/^share \(.*\)$/\1/p' "$WORK/pub.log" | head -1)
PEER=$(sed -n 's/^seeders \[\(.*\)\]$/\1/p' "$WORK/pub.log" | head -1)
[ -n "$SHARE" ] || fail "publish printed no share line"
[ -n "$PEER" ] || fail "publish printed no seeder address"

# --- 1. public-by-default assertions -----------------------------------------
HOST=${PEER%:*}
PORT=${PEER##*:}
case "$HOST" in
0.0.0.0 | 127.* | ::1 | localhost | '')
	fail "announced address $PEER is not dialable from another machine" ;;
esac
note "announces $PEER (dialable, not loopback, not wildcard)"
note "listen sockets for pid $PUBPID:"
lsof -nP -a -p "$PUBPID" -i | sed -n '2,$p' >&2
lsof -nP -a -p "$PUBPID" -i 2>/dev/null | grep -q "TCP \*:$PORT (LISTEN)" \
	|| fail "publisher is not listening on every interface at TCP port $PORT"

# --- 2. clone from another kernel over the LAN -------------------------------
printf '%s\n' "$SHARE" > "$WORK/share.txt"
note "cloning inside $IMAGE, dialing $PEER"
docker run --rm -v "$WORK:/e2e" "$IMAGE" sh -c \
	"GOT_CACHE=/tmp/gotcache /e2e/linux/got clone \"\$(cat /e2e/share.txt)\" --peer '$PEER' /e2e/clone" \
	> "$WORK/clone.log" 2>&1 || { cat "$WORK/clone.log"; fail "container clone"; }
grep -v 'WRN\|msg="error closing storage' "$WORK/clone.log" >&2 || true

[ -d "$WORK/clone/.git" ] || fail "container clone produced no repository"
git -C "$WORK/clone" fsck --strict --no-dangling || fail "fsck on the downloaded clone"

note "refs downloaded:"
git -C "$WORK/clone" for-each-ref --format='%(refname) %(objectname)' >&2
got_refs=$(git -C "$WORK/clone" for-each-ref --format='%(refname) %(objectname)' \
	| grep -v '^refs/remotes/' | sort)
want_refs=$(git -C "$WORK/origin.git" for-each-ref --format='%(refname) %(objectname)' | sort)
[ "$got_refs" = "$want_refs" ] || {
	printf 'downloaded:\n%s\nexpected:\n%s\n' "$got_refs" "$want_refs"
	fail "downloaded refs differ from the published repository"
}
note "downloaded refs equal the published repository"

head=$(git -C "$WORK/clone" rev-parse --verify HEAD)
want=$(git -C "$WORK/origin.git" rev-parse --verify HEAD)
[ "$head" = "$want" ] || fail "HEAD $head is not $want"

note "cache written by the download:"
du -sk "$WORK/clonecache" 2>/dev/null >&2 || true
note "OK: cross-machine clone verified ($head)"
