#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
#
# End-to-end check against a client this project does not own: aria2c, a widely used C++
# BitTorrent client, downloads a `got` seeder's chunk packs and the bytes are identical.
#
# Why this is worth its cost: every other test in the suite uses the same library got
# does, so a mistake in how got frames a torrent would be reproduced by both sides and
# pass. An independent implementation either accepts what got serves or it does not.
#
# How the two sides meet without public infrastructure: got never needs a tracker, but
# every mainstream client supports one, so the test runs a minimal BEP-3 tracker and gives
# aria2 the seeder's *own* torrent files with an announce URL added. The info dictionary
# is copied byte for byte — the info-hash is the identity the seeder serves by, so
# rewriting it would produce a torrent nobody is seeding.
#
#   host                                        container
#   got publish ── seeds chunk packs ──────────────────────────────┐
#   tracker  ──── announces the seeder ───▶ aria2c ── downloads ──┘
#
# Usage: scripts/e2e-interop.sh [REPO_PATH]
#   REPO_PATH  repository to publish (default: the repository holding this script)
#
# Requirements: go, git, docker, network access for the container image.

set -eu

REPO_PATH=${1:-$(cd "$(dirname "$0")/.." && pwd)}
IMAGE=${GOT_E2E_IMAGE:-alpine:3.20}
WORK=${GOT_E2E_WORK:-$(mktemp -d "${TMPDIR:-/tmp}/got-interop.XXXXXX")}
GOARCH_TARGET=$(go env GOARCH)

note() { printf 'interop: %s\n' "$*" >&2; }
fail() { note "FAIL: $*"; exit 1; }

note "work directory $WORK"
mkdir -p "$WORK/bin" "$WORK/linux" "$WORK/pub" "$WORK/dl"

# --- build -------------------------------------------------------------------
note "building got and the tracker"
(cd "$REPO_PATH" && go build -o "$WORK/bin/got" ./cmd/got \
	&& go build -o "$WORK/bin/tracker" ./internal/testtracker/cmd/tracker) || fail "build"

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
"$WORK/bin/got" init --repo "$WORK/origin.git" --bare --user "e2e <e2e@example.invalid>" \
	>/dev/null || fail "got init"
# A small chunk target so the publication has several pack torrents rather than one: the
# point is exchanging many pieces with an outside client, not exchanging one file.
GOT_CACHE="$WORK/pubcache" "$WORK/bin/got" publish --repo "$WORK/origin.git" \
	--listen 0.0.0.0:0 --offline --chunk-bytes 64k \
	--torrent "$WORK/pub/snapshot.torrent" > "$WORK/pub.log" 2>&1 &
PUBPID=$!
cleanup() {
	[ -n "${PUBPID:-}" ] && kill "$PUBPID" 2>/dev/null || true
	[ -n "${TRKPID:-}" ] && kill "$TRKPID" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

i=0
while [ "$i" -lt 120 ]; do
	grep -q '^serving;' "$WORK/pub.log" 2>/dev/null && break
	i=$((i + 1))
	sleep 1
done
grep -q '^serving;' "$WORK/pub.log" || { cat "$WORK/pub.log"; fail "publish did not start"; }
sed -n '1,5p' "$WORK/pub.log" >&2

SEEDER=$(sed -n 's/^seeders \[\(.*\)\]$/\1/p' "$WORK/pub.log" | head -1)
[ -n "$SEEDER" ] || fail "publish printed no seeder address"
HOST=${SEEDER%:*}
case "$HOST" in
0.0.0.0 | 127.* | ::1 | localhost | '') fail "seeder address $SEEDER is not reachable" ;;
esac
note "seeder is $SEEDER"

# The seeder stages each chunk pack next to the torrent that describes it; those are the
# torrents an outside client must be able to use.
TORRENT_DIR="$WORK/origin.git/got/data"
[ -d "$TORRENT_DIR" ] || fail "no staged torrents at $TORRENT_DIR"
PACK_COUNT=$(ls "$TORRENT_DIR"/*.pack.torrent 2>/dev/null | wc -l | tr -d ' ')
[ "$PACK_COUNT" -gt 1 ] || fail "expected several pack torrents, found $PACK_COUNT"
note "seeder stages $PACK_COUNT chunk packs, each with its own torrent"

# --- tracker -----------------------------------------------------------------
note "starting the tracker on $HOST"
"$WORK/bin/tracker" --torrents "$TORRENT_DIR" --out "$WORK/torrents" \
	--peer "$SEEDER" --advertise-host "$HOST" > "$WORK/tracker.log" 2>&1 &
TRKPID=$!
i=0
while [ "$i" -lt 60 ]; do
	grep -q '^ready$' "$WORK/tracker.log" 2>/dev/null && break
	i=$((i + 1))
	sleep 1
done
grep -q '^ready$' "$WORK/tracker.log" || { cat "$WORK/tracker.log"; fail "tracker did not start"; }
sed -n '1,3p' "$WORK/tracker.log" >&2
REWRITTEN=$(grep -c '^torrent ' "$WORK/tracker.log")
TOTAL_TORRENTS=$(ls "$TORRENT_DIR"/*.torrent 2>/dev/null | wc -l | tr -d ' ')
note "rewrote $REWRITTEN of $TOTAL_TORRENTS torrents to point at the tracker"
[ "$REWRITTEN" -eq "$TOTAL_TORRENTS" ] || fail "rewrote $REWRITTEN of $TOTAL_TORRENTS torrents"

# --- download with an independent client -------------------------------------
ls "$WORK/torrents"/*.torrent | sed 's/^/-- /' > "$WORK/aria2.input" 2>/dev/null || true
{
	for torrent in "$WORK"/torrents/*.torrent; do
		printf '%s\n' "$torrent"
	done
} > "$WORK/torrents.list"

note "downloading with aria2c in $IMAGE"
docker run --rm -v "$WORK:/e2e" -v "$WORK/torrents:/torrents:ro" -v "$WORK/dl:/dl" "$IMAGE" sh -c '
	set -eu
	apk add -q aria2 >/dev/null 2>&1 || { echo "aria2 install failed" >&2; exit 1; }
	# No DHT, no local peer discovery, no seeding: the tracker above is the only way to
	# find the seeder, so a successful download cannot be the swarm helping itself.
	args=""
	for t in /torrents/*.torrent; do args="$args $t"; done
	aria2c --dir=/dl --seed-time=0 --enable-dht=false --bt-enable-lpd=false \
		--enable-mmap=false --check-integrity=true --max-concurrent-downloads=6 \
		--summary-interval=0 --console-log-level=warn --file-allocation=none \
		--connect-timeout=5 --bt-stop-timeout=30 --bt-max-peers=8 $args
' > "$WORK/aria2.log" 2>&1 || { cat "$WORK/aria2.log"; fail "aria2c did not download"; }
grep -c 'OK' "$WORK/aria2.log" >/dev/null 2>&1 || true
tail -5 "$WORK/aria2.log" >&2

# --- compare bytes -----------------------------------------------------------
note "comparing what aria2 downloaded with what the publisher staged"
downloaded=$(ls -1 "$WORK/dl" | wc -l | tr -d ' ')
[ "$downloaded" -eq "$TOTAL_TORRENTS" ] || {
	ls -l "$WORK/dl" >&2
	fail "aria2 downloaded $downloaded files, expected $TOTAL_TORRENTS"
}
# The tracker listed every torrent it rewrote and the file it describes; the staged source
# next to each torrent is the publisher's own copy, so this compares bytes, not names.
mismatch=0
while read -r kind hash name path; do
	[ "${kind:-}" = torrent ] || continue
	[ -n "${name:-}" ] && [ -n "${path:-}" ] || fail "unreadable tracker line for $hash"
	source="$TORRENT_DIR/$(basename "${path%.torrent}")"
	got=$(sha256sum "$source" 2>/dev/null | cut -d' ' -f1)
	theirs=$(sha256sum "$WORK/dl/$name" 2>/dev/null | cut -d' ' -f1)
	# An empty digest on either side means a missing file, which must not read as a match.
	[ -n "$got" ] || fail "the publisher staged no $name"
	[ -n "$theirs" ] || fail "aria2 did not download $name"
	if [ "$got" != "$theirs" ]; then
		note "MISMATCH $name: publisher $got, aria2 $theirs"
		mismatch=$((mismatch + 1))
	fi
done <<EOF
$(grep '^torrent ' "$WORK/tracker.log")
EOF
[ "$mismatch" -eq 0 ] || fail "$mismatch of $TOTAL_TORRENTS files differ"

note "all $TOTAL_TORRENTS files are byte-identical after transfer through aria2c"
note "OK: an independent BitTorrent client fetched a got publication"
