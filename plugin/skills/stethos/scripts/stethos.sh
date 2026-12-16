#!/usr/bin/env bash
# Read-only access to this machine's state for the Claude Code skill.
# No LLM runs on the server: you pick the data and analyze it.
#
# Live (read from the OS now):
#   stethos.sh health                      is the server up?
#   stethos.sh now                         system + top processes + last hour's errors
#   stethos.sh system [sample]             CPU, load, memory, swap, volumes, network rates
#   stethos.sh processes [cpu|memory] [limit] [name] [pid|name]
#                                         top processes (last arg: name = sum per app)
#   stethos.sh logs [key=value ...]        the OS log: last=15m | start=.. end=..,
#                                         level=error|fault|warning|info|debug|default,
#                                         process=, subsystem=, category=, contains=,
#                                         predicate= (macOS), channel= (Windows),
#                                         limit=100, stats=process|subsystem|category|level,
#                                         timeout=60s
#   stethos.sh disk                        volumes now + latest folder scan
# History (recorded every 5 minutes, SQLite):
#   stethos.sh history '<SELECT ...>' [limit]   read-only SQL over the metrics view
#   stethos.sh names                       recorded metrics and their time range
#   stethos.sh schema                      endpoints, metrics, SQL view, tips
#
# Times: now, a duration ago (2h, 30m, 7d), unix seconds, RFC3339 or
# "YYYY-MM-DD HH:MM" local time.
# Server address: $STETHOS_SERVER (default http://localhost:8080). The server
# accepts local requests only unless its listen_address is 0.0.0.0.

set -euo pipefail

SERVER="${STETHOS_SERVER:-${ZENITH_SERVER:-http://localhost:8080}}"
SERVER="${SERVER%/}"
case "$SERVER" in http://*|https://*) ;; *) SERVER="http://$SERVER" ;; esac
TIMEOUT="${STETHOS_TIMEOUT:-${ZENITH_TIMEOUT:-330}}"

usage() { sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'; exit 64; }

fail_unreachable() {
  echo "stethos: cannot reach the stethos server at $SERVER" >&2
  echo "stethos: start the stethos server on this machine (setup: https://github.com/tmintner/prismic-zenith), or set STETHOS_SERVER" >&2
  exit 2
}

# get PATH [name value]... — GET with URL-encoded parameters; empty values skipped.
get() {
  local path=$1; shift
  local args=(-sS -G --max-time "$TIMEOUT" -w '\n%{http_code}')
  while [ $# -ge 2 ]; do
    [ -n "$2" ] && args+=(--data-urlencode "$1=$2")
    shift 2
  done
  local out code
  out=$(curl "${args[@]}" "$SERVER$path" 2>/dev/null) || fail_unreachable
  code=${out##*$'\n'}
  out=${out%$'\n'*}
  if [ "$code" = 404 ] && [ "${path#/data/disk}" = "$path" ]; then
    echo "stethos: $SERVER has no $path endpoint; the running stethos server is older than this skill: rebuild and restart it" >&2
    exit 1
  fi
  printf '%s\n' "$out"
  if [ "$code" = 403 ]; then
    echo "stethos: HTTP 403, the server only accepts local requests; use localhost/127.0.0.1 or an SSH tunnel" >&2
    exit 1
  fi
  if [ "$code" -ge 400 ]; then
    echo "stethos: HTTP $code from $path" >&2
    exit 1
  fi
}

need() { [ "$1" -ge "$2" ] || usage; }

# logs key=value... → GET /data/live/logs with those parameters.
logs() {
  local params=() kv
  for kv in "$@"; do
    case "$kv" in
      *=*) params+=("${kv%%=*}" "${kv#*=}") ;;
      *) echo "stethos: logs takes key=value arguments, got '$kv'" >&2; exit 64 ;;
    esac
  done
  get /data/live/logs ${params[@]+"${params[@]}"}
}

cmd=${1-}; [ $# -gt 0 ] && shift
case "$cmd" in
  health)
    out=$(curl -sS --max-time 5 "$SERVER/health" 2>/dev/null) || fail_unreachable
    printf '%s\n' "$out" ;;
  schema)    get /data/schema ;;
  system)    get /data/live/system sample "${1-}" ;;
  processes) get /data/live/processes sort "${1-}" limit "${2-}" name "${3-}" by "${4-}" ;;
  logs)      logs "$@" ;;
  history)   need $# 1; get /data/history/sql q "$1" limit "${2-}" ;;
  names)     get /data/history/names ;;
  now|snapshot)
    # Each section is independent; a failing one is reported and the rest still run.
    section() {
      local title=$1; shift
      echo "== $title"
      "$@" || echo "(failed)"
      echo
    }
    section "System now" get /data/live/system
    section "Top apps by CPU now (summed per app)" get /data/live/processes sort cpu limit 10 by name
    section "Top apps by memory now (summed per app)" get /data/live/processes sort memory limit 10 by name
    section "Error/fault log counts by process, last hour" logs last=1h level=error stats=process
    section "Latest error/fault log lines, last 15 minutes" logs last=15m level=error limit=20
    ;;
  disk)
    echo "== Volumes now"
    get /data/live/system sample 100ms | sed -n 's/.*"volumes":\(\[[^]]*\]\).*/\1/p' || echo "(failed)"
    echo
    echo "== Latest folder scan"
    get /data/disk/scan
    ;;
  *) usage ;;
esac
