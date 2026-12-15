#!/usr/bin/env bash
# Read-only access to Zenith's raw metrics and logs for the Claude Code skill.
# No LLM runs on the server: you write MetricsQL/LogsQL and analyze the data.
#
# Usage:
#   zenith.sh health                              is the server up?
#   zenith.sh schema                              metrics, labels, log fields, tips
#   zenith.sh metrics '<MetricsQL>' [time]        instant query (latest values)
#   zenith.sh range '<MetricsQL>' [start] [end] [step]   time series (default 1h, 5m)
#   zenith.sh names                               metric names that have data
#   zenith.sh labels <label> [match]              values of a label, e.g. process_name
#   zenith.sh logs '<LogsQL>' [limit] [start] [end]      log query (default 24h, 200)
#   zenith.sh fields <field> ['<LogsQL>']         values of a log field, with hit counts
#   zenith.sh snapshot                            overview of current system health
#   zenith.sh disk                                volumes + latest folder scan (largest
#                                                 folders/files, cleanup candidates)
#
# Times: "now", relative like 2h / -30m / 168h, unix seconds, or RFC3339.
# Server address: $ZENITH_SERVER (default http://localhost:8080). The server
# accepts local requests only unless its listen_address is 0.0.0.0.

set -euo pipefail

SERVER="${ZENITH_SERVER:-http://localhost:8080}"
SERVER="${SERVER%/}"
case "$SERVER" in http://*|https://*) ;; *) SERVER="http://$SERVER" ;; esac
TIMEOUT="${ZENITH_TIMEOUT:-60}"

usage() { sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'; exit 64; }

fail_unreachable() {
  echo "zenith: cannot reach zenith-server at $SERVER" >&2
  echo "zenith: start zenith-server on this machine (setup: https://github.com/tmintner/prismic-zenith), or set ZENITH_SERVER" >&2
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
  if [ "$code" = 404 ] && [ "${path#/data/}" != "$path" ]; then
    echo "zenith: $SERVER has no /data API; rebuild and restart zenith-server" >&2
    exit 1
  fi
  printf '%s\n' "$out"
  if [ "$code" = 403 ]; then
    echo "zenith: HTTP 403, the server only accepts local requests; use localhost/127.0.0.1 or an SSH tunnel" >&2
    exit 1
  fi
  if [ "$code" -ge 400 ]; then
    echo "zenith: HTTP $code from $path" >&2
    exit 1
  fi
}

need() { [ "$1" -ge "$2" ] || usage; }

cmd=${1-}; [ $# -gt 0 ] && shift
case "$cmd" in
  health)
    out=$(curl -sS --max-time 5 "$SERVER/health" 2>/dev/null) || fail_unreachable
    printf '%s\n' "$out" ;;
  schema)   get /data/schema ;;
  metrics)  need $# 1; get /data/metrics/query query "$1" time "${2-}" ;;
  range)    need $# 1; get /data/metrics/query_range query "$1" start "${2-}" end "${3-}" step "${4-}" ;;
  names)    get /data/metrics/names ;;
  labels)   need $# 1; get /data/metrics/label_values label "$1" match "${2-}" ;;
  logs)     need $# 1; get /data/logs/query query "$1" limit "${2-}" start "${3-}" end "${4-}" ;;
  fields)   need $# 1; get /data/logs/field_values field "$1" query "${2-*}" limit 50 ;;
  snapshot)
    # Each section is independent; a failing one is reported and the rest still run.
    section() {
      local title=$1; shift
      echo "== $title"
      "$@" || echo "(failed)"
      echo
    }
    section "CPU % now / 1h avg / 1h max" get /data/metrics/query query \
      'label_set(last_over_time(cpu_usage_pct[10m]), "stat", "now") or label_set(avg_over_time(cpu_usage_pct[1h]), "stat", "avg_1h") or label_set(max_over_time(cpu_usage_pct[1h]), "stat", "max_1h")'
    section "Memory MB used / free (latest)" get /data/metrics/query query \
      'label_set(last_over_time(memory_used_mb[10m]), "stat", "used") or label_set(last_over_time(memory_free_mb[10m]), "stat", "free")'
    section "Top 10 apps by CPU % (1h avg, summed over PIDs)" get /data/metrics/query query \
      'topk(10, sum by (process_name) (avg_over_time(process_cpu_pct[1h])))'
    section "Top 10 apps by memory MB (latest, summed over PIDs)" get /data/metrics/query query \
      'topk(10, sum by (process_name) (last_over_time(process_memory_mb[10m])))'
    section "Error/fault log counts by process (1h)" get /data/logs/query query \
      '_time:1h (messageType:i(error) OR messageType:i(fault)) | stats by (processName) count() hits | sort by (hits desc) | limit 15'
    section "Latest error/fault log lines (1h)" get /data/logs/query query \
      '_time:1h (messageType:i(error) OR messageType:i(fault)) | sort by (_time desc) | fields _time, processName, messageType, _msg' \
      limit 20
    ;;
  disk)
    echo "== Volumes (latest)"
    get /data/metrics/query query \
      'label_set(last_over_time(disk_used_bytes[10m]), "stat", "used") or label_set(last_over_time(disk_free_bytes[10m]), "stat", "free") or label_set(last_over_time(disk_total_bytes[10m]), "stat", "total")' \
      || echo "(failed)"
    echo
    echo "== Latest folder scan"
    get /data/disk/scan
    ;;
  *) usage ;;
esac
