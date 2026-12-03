#!/bin/sh
# Copyright (C) 2026 Pierre Poissinger
# SPDX-License-Identifier: GPL-3.0-or-later
# Execute the beginner publisher/consumer workflows with real binaries and
# isolated loopback state. The transcript is written to stdout; no output is
# synthesized by this script.
set -eu

ROOT=${1:?"usage: sh scripts/documentation-quickstart.sh WORK_DIR BIN_DIR"}
BIN=${2:?"usage: sh scripts/documentation-quickstart.sh WORK_DIR BIN_DIR"}
ROOT=$(cd "$ROOT" && pwd)
BIN=$(cd "$BIN" && pwd)
PUB="$ROOT/publisher"
AUTHOR="$ROOT/publisher-checkout"
CONSUMER="$ROOT/consumer"
POINTER="$ROOT/pointer.json"
PUB_CACHE="$ROOT/publisher-cache"
CON_CACHE="$ROOT/consumer-cache"
PUB_STATE="$ROOT/publisher-state"
CON_STATE="$ROOT/consumer-state"
BG_PID=
export PATH="$BIN:$PATH"
export GIT_TERMINAL_PROMPT=0

pub() {
  env GOT_CACHE="$PUB_CACHE" GOT_DAEMON_STATE_DIR="$PUB_STATE" \
    GOT_DHT=off GOT_NO_TRACKER=1 GOT_FETCH_TIMEOUT=90s GIT_TERMINAL_PROMPT=0 "$@"
}

con() {
  env GOT_CACHE="$CON_CACHE" GOT_DAEMON_STATE_DIR="$CON_STATE" \
    GOT_DHT=off GOT_NO_TRACKER=1 GOT_FETCH_TIMEOUT=90s GIT_TERMINAL_PROMPT=0 "$@"
}

show_command() {
  printf '$'
  for argument in "$@"; do
    case "$argument" in
      *[!A-Za-z0-9_./:=,@%+-]*)
        quoted=$(printf '%s' "$argument" | sed "s/'/'\\\\''/g")
        printf " '%s'" "$quoted"
        ;;
      *) printf ' %s' "$argument" ;;
    esac
  done
  printf '\n'
}

run_pub() {
  show_command "$@"
  pub "$@" 2>&1
}

run_con() {
  show_command "$@"
  con "$@" 2>&1
}

run_git() {
  show_command git "$@"
  git "$@" 2>&1
}

write_file() {
  path=$1
  text=$2
  printf '$ printf "%%s\\n" "%s" > "%s"\n' "$text" "$path"
  printf '%s\n' "$text" > "$path"
}

wait_for_serving() {
  log=$1
  pid=$2
  count=0
  while ! grep -q 'serving; press ctrl-c to stop' "$log" 2>/dev/null; do
    if ! kill -0 "$pid" 2>/dev/null; then
      cat "$log"
      return 1
    fi
    count=$((count + 1))
    if [ "$count" -ge 900 ]; then
      cat "$log"
      printf 'timed out waiting for serving line\n' >&2
      return 1
    fi
    sleep 0.1
  done
  cat "$log"
}

stop_background() {
  # A non-interactive POSIX shell starts background jobs with SIGINT ignored.
  # SIGTERM exercises the same graceful seeder shutdown without hanging wait.
  pid=$1
  kill -TERM "$pid"
  set +e
  wait "$pid"
  status=$?
  set -e
  if [ "$status" -ne 0 ] && [ "$status" -ne 130 ]; then
    return "$status"
  fi
  BG_PID=
}

publisher_peer() {
  pub got daemon status 2>/dev/null | sed -n 's/^swarm: listening on //p' | \
    tr ',' '\n' | sed 's/^ *//' | grep '^127\.0\.0\.1:' | head -n 1
}

cleanup() {
  if [ -n "$BG_PID" ]; then
    kill -KILL "$BG_PID" 2>/dev/null || true
  fi
  pub got daemon stop >/dev/null 2>&1 || true
  con got daemon stop >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

mkdir -p "$ROOT"
printf '# Publisher: initialise and commit\n'
run_pub got init --repo "$PUB" --user "Publisher <publisher@example.com>"
write_file "$PUB/README.md" '# published with got'
run_pub got add --repo "$PUB" README.md
run_pub got commit --repo "$PUB" -m "first commit"

printf '\n# Publisher: publish, copy the exact share line, and seed\n'
PUBLISH_LOG="$ROOT/publish.log"
show_command got publish --repo "$PUB" --pointer "$POINTER" --listen 127.0.0.1:0 --offline --no-tracker
env GOT_CACHE="$PUB_CACHE" GOT_DAEMON_STATE_DIR="$PUB_STATE" \
  GOT_DHT=off GOT_NO_TRACKER=1 GOT_FETCH_TIMEOUT=90s GIT_TERMINAL_PROMPT=0 \
  got publish --repo "$PUB" --pointer "$POINTER" --listen 127.0.0.1:0 --offline --no-tracker >"$PUBLISH_LOG" 2>&1 &
BG_PID=$!
wait_for_serving "$PUBLISH_LOG" "$BG_PID"
SHARE=$(sed -n 's/^share //p' "$PUBLISH_LOG" | tail -n 1)
test -n "$SHARE"
case "$SHARE" in gotp1:*) ;; *) printf 'invalid share line\n' >&2; exit 1;; esac
printf 'copy this complete line to the consumer: share %s\n' "$SHARE"

printf '\n# Consumer: clone only the shared gotp1 locator\n'
run_con got clone --offline --no-tracker "$SHARE" "$CONSUMER"
run_git -C "$CONSUMER" log --oneline -1

printf '\n# Publisher: Ctrl-C hands the foreground seed to the daemon\n'
stop_background "$BG_PID"
run_pub got daemon status
run_pub got daemon statistics
run_pub got daemon jobs list
run_pub got daemon repo list

printf '\n# Consumer: inspect verified content, torrents, jobs, and transfer totals\n'
run_con got daemon status
run_con got daemon statistics
run_con got daemon jobs list
run_con got cache info --cache "$CON_CACHE"

printf '\n# Publisher: authenticated push from a second publisher checkout\n'
PUB_PEER=$(publisher_peer)
test -n "$PUB_PEER"
run_pub got clone --pointer "$POINTER" --peer "$PUB_PEER" --offline --no-tracker "$AUTHOR"
run_git -C "$AUTHOR" remote set-url origin "got::$POINTER"
run_git -C "$AUTHOR" config user.name "Publisher"
run_git -C "$AUTHOR" config user.email "publisher@example.com"
write_file "$AUTHOR/pushed.txt" 'published through got push'
run_pub got add --repo "$AUTHOR" pushed.txt
run_pub got commit --repo "$AUTHOR" -m "pushed commit"
printf '$ (cd %s && got push origin main)\n' "$AUTHOR"
(cd "$AUTHOR" && pub got push origin main) 2>&1
run_pub got resolve --pointer "$POINTER" --offline --no-tracker

printf '\n# Consumer: pull sequence 2 from the publisher daemon\n'
run_con got pull --repo "$CONSUMER" --pointer "$POINTER" --peer "$PUB_PEER" --offline --no-tracker
run_con got daemon statistics

printf '\n# Consumer: make a local commit while the publisher moves to sequence 3\n'
run_git -C "$CONSUMER" config user.name "Consumer"
run_git -C "$CONSUMER" config user.email "consumer@example.com"
write_file "$CONSUMER/local-note.txt" 'consumer local change'
run_con got add --repo "$CONSUMER" local-note.txt
run_con got commit --repo "$CONSUMER" -m "consumer note"
write_file "$AUTHOR/pushed-again.txt" 'a second publisher update'
run_pub got add --repo "$AUTHOR" pushed-again.txt
run_pub got commit --repo "$AUTHOR" -m "second pushed commit"
printf '$ (cd %s && got push origin main)\n' "$AUTHOR"
(cd "$AUTHOR" && pub got push origin main) 2>&1

printf '\n# Consumer: diverged pull records upstream, then rebase replays the local commit\n'
show_command got pull --repo "$CONSUMER" --pointer "$POINTER" --peer "$PUB_PEER" --offline --no-tracker
set +e
DIVERGED=$(con got pull --repo "$CONSUMER" --pointer "$POINTER" --peer "$PUB_PEER" --offline --no-tracker 2>&1)
DIVERGED_STATUS=$?
set -e
printf '%s\n' "$DIVERGED"
test "$DIVERGED_STATUS" -ne 0
printf '%s\n' "$DIVERGED" | grep -q "got rebase"
run_con got rebase --repo "$CONSUMER"
run_git -C "$CONSUMER" log --oneline -3
run_git -C "$CONSUMER" fsck --strict --no-dangling --no-progress

printf '\n# Consumer: explicit cache seeding and final monitoring\n'
SEED_LOG="$ROOT/seed.log"
show_command got seed --cache "$CON_CACHE" --listen 127.0.0.1:0 --offline --no-tracker
env GOT_CACHE="$CON_CACHE" GOT_DAEMON_STATE_DIR="$CON_STATE" \
  GOT_DHT=off GOT_NO_TRACKER=1 GOT_FETCH_TIMEOUT=90s GIT_TERMINAL_PROMPT=0 \
  got seed --cache "$CON_CACHE" --listen 127.0.0.1:0 --offline --no-tracker >"$SEED_LOG" 2>&1 &
BG_PID=$!
wait_for_serving "$SEED_LOG" "$BG_PID"
stop_background "$BG_PID"
run_con got daemon statistics
run_con got daemon jobs list
run_con got resolve --packed "$SHARE" --offline --no-tracker
run_con got resolve --pointer "$POINTER" --peer "$PUB_PEER" --offline --no-tracker

printf '\n# Publisher: explicit serve recovery after stopping the daemon\n'
run_pub got daemon stop
SERVE_LOG="$ROOT/serve.log"
show_command got serve --repo "$PUB" --pointer "$POINTER" --listen 127.0.0.1:0 --offline --no-tracker
env GOT_CACHE="$PUB_CACHE" GOT_DAEMON_STATE_DIR="$PUB_STATE" \
  GOT_DHT=off GOT_NO_TRACKER=1 GOT_FETCH_TIMEOUT=90s GIT_TERMINAL_PROMPT=0 \
  got serve --repo "$PUB" --pointer "$POINTER" --listen 127.0.0.1:0 --offline --no-tracker >"$SERVE_LOG" 2>&1 &
BG_PID=$!
wait_for_serving "$SERVE_LOG" "$BG_PID"
stop_background "$BG_PID"
run_pub got daemon status
run_pub got daemon statistics

run_con got daemon stop
run_pub got daemon stop
printf '\nquickstart workflow: PASS\n'
