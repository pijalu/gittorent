#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
#
# End-to-end check across a real NAT: publish a repository from behind a router that
# forwards one port and (like most home routers) does not hairpin, then clone it from
# the other side.
#
# Three network namespaces inside a throwaway Linux container:
#
#   wan (198.51.100.2) ─── router (198.51.100.1 / 10.9.0.1) ─── lan (10.9.0.2)
#
# The router masquerades outbound traffic and forwards TCP 7000 to the publisher on
# 10.9.0.2:6881. It deliberately has no hairpin rule, which is the condition that made
# a seeder dial its own address (see docs/production-readiness.md, finding 6).
#
# Then it does the same thing the way a home router is supposed to: a test-only UPnP
# gateway runs in the router namespace, the publisher asks it for a mapping, and a second
# consumer clones using only the share string — no --peer, no address typed by hand.
#
# What this proves, none of which loopback can:
#   1. the publisher's announcement is its private LAN address, which no consumer on the
#      wan side can dial — the honest state of the world before a forward exists;
#   2. a clone crosses the NAT through the forwarded port and verifies;
#   3. the wrapper costs nothing: refs and HEAD land equal to the published repository;
#   4. the announced LAN address really is unreachable from outside, so the forward (or a
#      UPnP mapping) is load-bearing, not decoration;
#   5. automatic port mapping works: the gateway's own rule, not a hand-written one, is
#      what makes the announced external address reachable.
#
# Usage: scripts/e2e-nat.sh [REPO_PATH]
#   REPO_PATH  repository to publish (default: the repository holding this script)
#
# Requirements: go, git, docker. The container runs privileged because a router needs
# NET_ADMIN for namespaces, nftables and the ip_forward sysctl. Nothing on the host's
# network is touched: every interface involved lives inside the container's own kernel.

set -eu

REPO_PATH=${1:-$(cd "$(dirname "$0")/.." && pwd)}
IMAGE=${GOT_E2E_IMAGE:-alpine:3.20}
WORK=${GOT_E2E_WORK:-$(mktemp -d "${TMPDIR:-/tmp}/got-nat.XXXXXX")}
GOARCH_TARGET=$(go env GOARCH)

note() { printf 'nat: %s\n' "$*" >&2; }
fail() { note "FAIL: $*"; exit 1; }

note "work directory $WORK"
mkdir -p "$WORK/linux" "$WORK/host"

# --- build -------------------------------------------------------------------
note "building got for the host (initialisation) and for linux/$GOARCH_TARGET (the container)"
# CGO_ENABLED=0 is what makes the container binaries static. On a Linux host the default is 1,
# which links glibc; alpine is musl, and the failure looks like a missing file rather than a
# missing loader. The macOS default already cross-compiles statically, which is why this only
# ever failed on CI.
(cd "$REPO_PATH" && go build -o "$WORK/host/got" ./cmd/got \
	&& CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" go build -o "$WORK/linux/got" ./cmd/got \
	&& CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" go build -o "$WORK/linux/git-remote-got" ./cmd/git-remote-got \
	&& CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" go build -o "$WORK/linux/testigd" ./internal/testigd/cmd/testigd) \
	|| fail "build"

# --- the repository to publish ----------------------------------------------
note "preparing a bare copy of $REPO_PATH"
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
"$WORK/host/got" init --repo "$WORK/origin.git" --bare --user "e2e <e2e@example.invalid>" \
	>/dev/null || fail "got init"

# --- the container script ----------------------------------------------------
cat > "$WORK/nat.sh" <<'INNER'
set -eu
note() { printf 'nat: %s\n' "$*" >&2; }
fail() { note "FAIL: $*"; exit 1; }

apk add -q git iproute2 nftables netcat-openbsd >/dev/null 2>&1 || fail "apk install"
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
# The container runs as root over a bind mount owned by the host user, so git refuses every
# repository under /e2e as "dubious ownership". The whole mount is this test's own work
# directory in a throwaway container, so trusting it is the narrow claim being made.
git config --global --add safe.directory '*'
# Everything got touches lives on the container's own filesystem. /e2e is a bind mount from
# the host: packs written through it can read back truncated, and the torrent database is
# mmap'd, which faults outright. Only the binaries stay on the mount.
cp -a /e2e/origin.git /tmp/origin.git || fail "copy the repository into the container"

# --- topology ----------------------------------------------------------------
ip netns add wan
ip netns add router
ip netns add lan
ip -n router link add wan0 type veth peer name wanp netns wan
ip -n router link add lan0 type veth peer name lanp netns lan
ip -n wan addr add 198.51.100.2/24 dev wanp
ip -n router addr add 198.51.100.1/24 dev wan0
ip -n router addr add 10.9.0.1/24 dev lan0
ip -n lan addr add 10.9.0.2/24 dev lanp
for n in wan router lan; do ip -n $n link set lo up; done
ip -n router link set wan0 up
ip -n router link set lan0 up
ip -n wan link set wanp up
ip -n lan link set lanp up
ip -n lan route add default via 10.9.0.1
ip -n wan route add default via 198.51.100.1

ip netns exec router nft add table ip nat
ip netns exec router nft 'add chain ip nat post { type nat hook postrouting priority 100; }'
ip netns exec router nft 'add chain ip nat pre { type nat hook prerouting priority -100; }'
ip netns exec router nft 'add chain ip nat fwdch { type filter hook forward priority 0; policy accept; }'
# Outbound: everything from the LAN leaves as the router's wan address.
ip netns exec router nft add rule ip nat post oifname wan0 masquerade
# A real NAT does not route private space from outside: only the forwarded port crosses.
# New connections only, so replies to the LAN's own outbound traffic still return.
ip netns exec router nft add rule ip nat pre iifname wan0 ip daddr 10.9.0.0/24 ct state new drop
# The single port forward a user would set up (or a router would install over UPnP).
# The counter is what proves the clone below really traversed the forward.
ip netns exec router nft add rule ip nat pre iifname wan0 tcp dport 7000 counter dnat to 10.9.0.2:6881
# No hairpin: the LAN cannot reach its own service through the wan address.
ip netns exec router nft add rule ip nat fwdch iifname lan0 ip daddr 198.51.100.1 tcp dport 7000 drop
ip netns exec router sysctl -qw net.ipv4.ip_forward=1
note "router: masquerade on wan0, forward 7000 -> 10.9.0.2:6881, no hairpin"

ip netns exec lan ping -c1 -W2 198.51.100.2 >/dev/null 2>&1 || fail "lan cannot reach wan"
note "lan reaches wan and is masqueraded"

# --- publish from behind the NAT --------------------------------------------
# The port is pinned so the forward can name it; everything else is the default path.
# Caches live on the container's own filesystem: the torrent database is mmap'd, and
# a bind mount from the host (virtiofs) faults instead of reading. /e2e is only for
# the binaries and the repository under test.
ip netns exec lan env GOT_CACHE=/tmp/pubcache GOT_DHT=off \
	/e2e/linux/got publish --repo /tmp/origin.git --listen 0.0.0.0:6881 --offline \
	--pointer /tmp/pointer.json --torrent /tmp/repo.torrent > /tmp/pub.log 2>&1 &
PUB=$!
trap 'kill $PUB 2>/dev/null || true' EXIT INT TERM
i=0
while [ "$i" -lt 120 ]; do
	grep -q '^serving;' /tmp/pub.log 2>/dev/null && break
	# A publisher that died will never print its banner, and waiting two minutes to say so
	# hides the reason it died.
	kill -0 $PUB 2>/dev/null || break
	i=$((i + 1))
	sleep 1
done
grep -q '^serving;' /tmp/pub.log || { cat /tmp/pub.log; fail "publish did not start"; }
sed -n '1,3p' /tmp/pub.log >&2

PEER=$(sed -n 's/^seeders \[\(.*\)\]$/\1/p' /tmp/pub.log | head -1)
[ -n "$PEER" ] || { cat /tmp/pub.log; fail "publish printed no seeder address"; }
note "announced seed address: $PEER"
case "$PEER" in
0.0.0.0:* | 127.* | \[::1\]* | "") fail "announced address $PEER is not dialable" ;;
esac
# Behind a NAT the honest announcement is the private address: reachable only if the
# router forwards it. Assert we say so rather than claiming a public address we lack.
case "$PEER" in
10.9.0.2:6881) note "announce is the private LAN address, as a host behind a NAT should" ;;
*) fail "expected the LAN address 10.9.0.2:6881, got $PEER" ;;
esac
ip netns exec lan ss -ltn 2>/dev/null | grep -q '0.0.0.0:6881' \
	|| { ip netns exec lan ss -ltn >&2; fail "publisher is not listening on every interface"; }

# --- the announced address is useless from outside ---------------------------
if ip netns exec wan nc -z -w2 10.9.0.2 6881 2>/dev/null; then
	fail "the private LAN address answered from the wan side; the topology is wrong"
fi
note "private announced address 10.9.0.2:6881 is unreachable from wan, as expected"

# --- no hairpin --------------------------------------------------------------
if ip netns exec lan nc -z -w2 198.51.100.1 7000 2>/dev/null; then
	fail "the router hairpinned; the no-hairpin condition was not simulated"
fi
note "no hairpin: the publisher cannot reach itself through the external address"

# --- clone from the other side of the NAT ------------------------------------
note "cloning from wan through the forwarded port 198.51.100.1:7000"
ip netns exec wan env GOT_CACHE=/tmp/clonecache GOT_DHT=off \
	/e2e/linux/got clone --pointer /tmp/pointer.json --peer 198.51.100.1:7000 --offline \
	/tmp/clone > /tmp/clone.log 2>&1 || { cat /tmp/clone.log; fail "clone through the NAT"; }
sed -n '1,4p' /tmp/clone.log >&2

[ -d /tmp/clone/.git ] || fail "clone produced no repository"
git -C /tmp/clone fsck --strict --no-dangling || fail "fsck on the downloaded clone"

got_refs=$(git -C /tmp/clone for-each-ref --format='%(refname) %(objectname)' \
	| grep -v '^refs/remotes/' | sort)
want_refs=$(git -C /tmp/origin.git for-each-ref --format='%(refname) %(objectname)' | sort)
[ "$got_refs" = "$want_refs" ] || {
	printf 'downloaded:\n%s\nexpected:\n%s\n' "$got_refs" "$want_refs"
	fail "downloaded refs differ from the published repository"
}
head=$(git -C /tmp/clone rev-parse --verify HEAD)
want=$(git -C /tmp/origin.git rev-parse --verify HEAD)
[ "$head" = "$want" ] || fail "HEAD $head is not $want"

note "cache written by the download:"
du -sk /tmp/clonecache >&2 2>/dev/null || true

# The forward's own counter is the proof that the bytes crossed the NAT. Without it the
# clone could have been served by something that never left the LAN.
forwarded=$(ip netns exec router nft list chain ip nat pre \
	| sed -n 's/.*tcp dport 7000 counter packets \([0-9]*\).*/\1/p')
[ -n "$forwarded" ] || { ip netns exec router nft list chain ip nat pre >&2; fail "no forward counter"; }
[ "$forwarded" -gt 0 ] || fail "the clone did not traverse the port forward"
note "port forward carried $forwarded packets"
note "OK: cloned through a NAT and verified ($head, via 198.51.100.1:7000)"

# --- the same thing the way a home router does it: UPnP ----------------------
# The manual forward above proves traversal. This proves the automatic path a user is
# promised: a gateway that answers UPnP, a publisher that asks for a mapping, and a
# consumer that has nothing but the share string.
kill $PUB 2>/dev/null || true
wait $PUB 2>/dev/null || true
trap - EXIT INT TERM

ip netns exec router /e2e/linux/testigd --external-ip 198.51.100.1 \
	--http 10.9.0.1:5000 --advertise-host 10.9.0.1 --ssdp-interface lan0 \
	--nft-table nat --nft-chain pre --nft-in-interface wan0 --verbose \
	> /tmp/igd.log 2>&1 &
IGD=$!
trap 'kill $IGD 2>/dev/null || true' EXIT INT TERM
i=0
while [ "$i" -lt 60 ]; do
	grep -q '^testigd: external' /tmp/igd.log 2>/dev/null && break
	i=$((i + 1))
	sleep 1
done
grep -q '^testigd: external' /tmp/igd.log || { cat /tmp/igd.log; fail "testigd did not start"; }
head -1 /tmp/igd.log >&2

# Publish again on a fresh port. Nothing forwards 6882 by hand: only the gateway can.
ip netns exec lan env GOT_CACHE=/tmp/pubcache2 GOT_DHT=off \
	/e2e/linux/got publish --repo /tmp/origin.git --listen 0.0.0.0:6882 --offline \
	--pointer /tmp/pointer2.json > /tmp/pub2.log 2>&1 &
PUB2=$!
trap 'kill $PUB2 $IGD 2>/dev/null || true' EXIT INT TERM
i=0
while [ "$i" -lt 120 ]; do
	grep -q '^serving;' /tmp/pub2.log 2>/dev/null && break
	i=$((i + 1))
	sleep 1
done
grep -q '^serving;' /tmp/pub2.log || { cat /tmp/pub2.log; cat /tmp/igd.log; fail "second publish did not start"; }
PEERS2=$(sed -n 's/^seeders \[\(.*\)\]$/\1/p' /tmp/pub2.log | head -1)
SHARE2=$(sed -n 's/^share \(.*\)$/\1/p' /tmp/pub2.log | head -1)
note "announced seed addresses: $PEERS2"
[ -n "$SHARE2" ] || { cat /tmp/pub2.log; fail "second publish printed no share line"; }

# The gateway must have been asked, and must have reported the address it was told to.
if ! grep -q 'mapped TCP 6882' /tmp/igd.log; then
	cat /tmp/igd.log
	fail "the publisher never asked the gateway to map its port"
fi
note "the gateway's own account of the exchange:"
grep -E 'answered M-SEARCH|served the device description|mapped (TCP|UDP)' /tmp/igd.log \
	| sed -n '1,6p' >&2
case "$PEERS2" in
*198.51.100.1:6882*) note "announce carries the gateway's external address 198.51.100.1:6882" ;;
*) cat /tmp/pub2.log; fail "announce does not carry the external address: $PEERS2" ;;
esac

# Only the gateway's rule maps 6882, so a clone that succeeds used the mapping.
if ip netns exec wan nc -z -w2 10.9.0.2 6882 2>/dev/null; then
	fail "the private address answered from wan; the mapping cannot be what worked"
fi
note "cloning from wan with only the share string (no --peer, no address typed)"
ip netns exec wan env GOT_CACHE=/tmp/clonecache2 GOT_DHT=off \
	/e2e/linux/got clone "$SHARE2" --offline /tmp/clone2 > /tmp/clone2.log 2>&1 \
	|| { cat /tmp/clone2.log; cat /tmp/igd.log; fail "clone through the UPnP mapping"; }
sed -n '1,4p' /tmp/clone2.log >&2
git -C /tmp/clone2 fsck --strict --no-dangling || fail "fsck on the UPnP-mapped clone"
mapped_head=$(git -C /tmp/clone2 rev-parse --verify HEAD)
[ "$mapped_head" = "$want" ] || fail "UPnP clone HEAD $mapped_head is not $want"
note "OK: a publisher behind a NAT became reachable through its own UPnP mapping ($mapped_head)"
INNER

note "running the namespaces inside $IMAGE (privileged: namespaces, nftables, ip_forward)"
docker run --rm --privileged -v "$WORK:/e2e" "$IMAGE" sh /e2e/nat.sh || fail "nat scenario"
note "OK: NAT traversal verified"
