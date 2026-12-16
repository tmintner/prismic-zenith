---
name: zenith
description: Investigate this machine's performance and health, live from the OS and from the history Zenith records — CPU, memory, per-process usage, network, disk space and the largest folders and files, system logs and errors, and (on Windows) SRUM per-app history. Use when the user asks things like "why is my machine slow", "what's using my CPU/memory right now", "what used the most CPU today", "my disk is full, what can I clean up", "what's taking up space", "any errors in the logs in the last hour", or wants health recommendations.
argument-hint: "<question about this machine> | now"
allowed-tools: Bash(${CLAUDE_SKILL_DIR}/scripts/zenith.sh:*), Bash(bash ${CLAUDE_SKILL_DIR}/scripts/zenith.sh:*)
---

# Zenith system telemetry

`zenith-server` runs on this machine. It answers **live** requests by reading
the OS at request time (processes, CPU, memory, volumes, network, and the OS's
own log), and it records a small **history** every 5 minutes in SQLite for
what the OS throws away (CPU, memory, per-process usage, network counters,
volume usage, folder scans, SRUM on Windows). **You** pick the data, run it,
and explain; the server makes no LLM call for these requests.

Run the helper by its full path (it works from any folder):

```bash
${CLAUDE_SKILL_DIR}/scripts/zenith.sh <command> [args]
```

| Command | Returns |
|---|---|
| `health` | `{"status": "ok"}` if the server is up |
| `now` | Live overview: system, top apps by CPU and memory, last hour's error counts by process, latest error lines |
| `system [sample]` | Live CPU %, load, memory, swap, uptime, volumes, network throughput per interface |
| `processes [cpu\|memory] [limit] [name] [pid\|name]` | Live top processes over a 1 s sample; last argument `name` sums all processes of an app |
| `logs key=value ...` | The OS log, read live (see below) |
| `disk` | Volumes now + the latest folder scan: largest folders and files, cleanup candidates with hints |
| `history '<SELECT ...>' [limit]` | Read-only SQL over the recorded history, `{columns, rows, truncated}` |
| `names` | Recorded metrics with sample counts and first/last sample time |
| `schema` | Endpoints, every recorded metric (labels, unit, cadence, platform), the SQL view, tips |

Times may be `now`, a duration ago (`2h`, `30m`, `7d`), unix seconds, RFC3339,
or local `YYYY-MM-DD HH:MM`.

The server only accepts requests from its own machine by default
(`listen_address` is `127.0.0.1`). To read another machine, the user can open
an SSH tunnel (`ssh -L 8080:localhost:8080 windows11.local`) and you keep the default
address. Or, if that server was started with `listen_address` set to `0.0.0.0`,
set `ZENITH_SERVER` (e.g. `http://windows11.local:8080`). A 403 response means
the request didn't look local: use `localhost` or `127.0.0.1` in the address.

## Live first, history only for the past

- **Questions about now** ("why is it slow?", "what's using memory?", "how
  full is my disk?"): use `now`, `system`, `processes`. Don't query history
  for these: live data is exact and current, history is up to 5 minutes old.
- **Errors, crashes, events**, now or in the past: use `logs`. The OS keeps
  its own log history, so logs are always read live, even for "yesterday".
- **Questions about the past** ("today", "last 24 hours", "this morning",
  "since Monday", "when did it spike", trends, averages, peaks): use
  `history`. Check `names` first to see how far back the data goes; history
  only covers the time `zenith-server` has been running (30 days at most by
  default). Say so when the period asked about starts before the first sample.
- A question that mixes both ("is Chrome always this heavy?") gets both: live
  for now, history for the comparison.

## Workflow

1. Run `health`. Exit code 2 means the server is not running or not
   installed: tell the user. Zenith needs `zenith-server` running on this
   same machine. It is built from https://github.com/tmintner/prismic-zenith
   (`make build-mac` or `make build-windows`, then `./bin/zenith-server`;
   the README there has the full setup). If you are running in a cloud
   environment rather than on the user's own computer (for example a
   claude.ai chat), `localhost` is not their machine: say that Zenith only
   works in Claude Code on the computer that runs `zenith-server`, and stop.
   Don't start it yourself unless asked; it runs indefinitely, so if asked,
   run it in the background. The skill needs no LLM provider, and the server
   starts without one by default; if the user's `config.json` sets another
   `llm_provider`, `-provider none` skips starting or downloading a local
   model. A "no ... endpoint" error means the running binary is older than
   this skill: it needs a rebuild and restart.
2. For broad questions start with `now`, then drill into whatever stands out
   (`processes memory 30`, `logs process=... last=1h`, and so on).
3. Before writing SQL the first time in a conversation, run `schema` (and
   `names`) so you use real metric names. Don't guess them.
4. Aggregate on the server instead of pulling raw data: `stats=` for logs,
   `GROUP BY`/`ORDER BY ... LIMIT` in SQL, `by=name` (fourth `processes`
   argument) for per-app totals.
5. If a request errors, read the message (SQL errors come from SQLite, log
   errors from `log show` or the Event Log), fix it, and retry. Empty results
   usually mean a window that is too short or old, a wrong name (check
   `names`, or `logs ... stats=process` for process names), or a metric not
   collected on this platform.
6. Answer from the data only: cite the actual numbers, process names and time
   ranges you saw, say what you queried, and say plainly when there is no data.
   Never invent values. Recommendations should point at specific processes or
   errors you found.

## Logs

`logs` reads the macOS unified log (`log show`) or the Windows Event Log
(System and Application) at request time. Entries come back newest first.

| Key | Meaning |
|---|---|
| `last=15m` | Window ending now (default 15m, at most 7d). Or `start=` and `end=` for a fixed range ("what happened at 2pm": `start="2026-12-15 13:50" end="2026-12-15 14:10"`) |
| `level=` | `error` (includes macOS fault and Windows critical), `fault`, `warning` (Windows), `info`, `debug`, `default` |
| `process=` | Exact process name, case-insensitive (`kernel`, `WindowServer`); on Windows the event provider |
| `subsystem=` | macOS subsystem substring (`com.apple.wifi`); on Windows the channel |
| `category=` | macOS category |
| `contains=` | Text in the message, case-insensitive |
| `predicate=` | macOS only: any extra `log show` predicate, ANDed with the rest |
| `stats=` | `process`, `subsystem`, `category` or `level`: count matches per value instead of listing them |
| `limit=100` | Newest entries to return (max 5000); `truncated` says more matched |
| `timeout=60s` | Up to 5m for big windows |

Start broad questions with `stats=` (cheap to read), then list entries for
the processes that stand out. A busy Mac logs tens of thousands of lines per
minute, so always filter (`level=error`, `process=`, `contains=`) when the
window is longer than a few minutes; an unfiltered 24h window will time out.
If a result has a `note` about a timeout, only the oldest part of the window
was read: narrow it. How far back logs go depends on the OS: macOS keeps
errors for days but drops chatty lower levels sooner; Windows channels are
capped by size.

## History (SQL)

`history` runs one read-only `SELECT` (or `WITH`) against SQLite. The
`metrics` view has one row per sample:

`name, ts, time, value, labels, process_name, pid, app_name, user_name, source, interface, mountpoint, path, category, root`

- `ts` is unix seconds: filter on it, e.g. `ts >= unixepoch('now', '-24 hours')`
  or `ts >= unixepoch('now', 'localtime', 'start of day', 'utc')` for today (local midnight).
- `time` is local `YYYY-MM-DD HH:MM:SS` text for display and bucketing:
  `substr(time, 1, 13)` is the hour.
- `labels` is the full JSON label object: `json_extract(labels, '$.fstype')`.
- Always filter on `name` and `ts` first.

Notes:

- `process_*` metrics have one row per pid, so an app with several processes
  (Chrome helpers) or one that restarted appears several times. Per-app CPU at
  each collection: `SUM(value) ... GROUP BY process_name, ts` in a subquery,
  then `AVG`/`MAX` of those sums. `process_cpu_pct` is percent of one core
  averaged over the 5-minute interval; processes are recorded when they use at
  least 50 MB or 1% CPU, so short bursts between samples can be missed.
- `network_bytes_*_total` are counters since boot per interface: use
  `value - LAG(value) OVER (PARTITION BY interface ORDER BY ts)` for traffic
  per interval (ignore negative differences: a reboot).
- Folder scan metrics arrive every 6 hours; for growth compare the newest
  and oldest `folder_size_bytes` per `path`.
- SRUM rows (Windows, `source = 'srum'`) each hold about an hour of usage:
  `SUM` them for totals, grouped by `app_name`. CPU values are cycle counts, so
  compare apps relative to each other. Windows only adds SRUM rows when it
  flushes (about hourly), so the latest hour is missing: use `processes` for
  now. Rows with `source IS NULL` are live cumulative per-process I/O counters;
  don't add them to SRUM sums.

## Disk space and cleanup

For "what's using my disk" or "what can I clean up", run `disk`. The folder
scan report (JSON) has:

- `roots`: total bytes, files and `errors` (unreadable folders) per scanned
  root, normally the home folder. Many errors usually mean macOS privacy
  permissions blocked parts of the scan (Full Disk Access fixes it); say so,
  because totals will be low.
- `folders`: the largest folders down to a few levels deep, sorted by size.
  Parents come before children, so read it as a tree: find the big top-level
  folders, then which subfolders make them big.
- `large_files`: the biggest individual files with modification times. Old,
  large files (disk images, videos, archives, VM disks) are good leads.
- `cleanup_candidates`: caches, `node_modules`, Xcode DerivedData and
  simulators, the Trash, Downloads and similar, with a `hint` saying how to
  clear each one safely.
- `started_at`/`finished_at`: the scan runs every few hours, so mention when
  the data is from. A 404 means no scan has finished yet (the first one runs
  at startup and can take several minutes).

Give a prioritized list: biggest safe wins first (with the hint's command or
action), then large items the user should review themselves. **Never delete
anything yourself.** Recommend; let the user decide and do it. Treat
Downloads and large personal files as "review", not "safe to delete". Sizes
are bytes: convert to GB (1e9) when you report them.

## Live data notes

- `processes` and `system` sample CPU over one second (`system 3s` for a
  longer sample). `cpu_pct` is percent of one core, so a busy app can exceed
  100% on a multi-core machine.
- Processes owned by other users (root daemons) may be unreadable without
  admin rights; `unreadable` counts them. Mention it if the numbers look low.
- On macOS, `/` is the read-only system volume and `/System/Volumes/Data`
  holds user data; APFS volumes in one container share free space.

## Examples

```bash
Z=${CLAUDE_SKILL_DIR}/scripts/zenith.sh
$Z now
$Z processes memory 20 "" name
$Z processes cpu 10 chrome
$Z logs last=1h level=error stats=process
$Z logs last=30m process=WindowServer level=error limit=20
$Z logs last=1d level=fault contains=panic stats=process
$Z history "SELECT substr(time, 1, 13) AS hour, ROUND(AVG(value), 1) AS avg_cpu, ROUND(MAX(value), 1) AS max_cpu FROM metrics WHERE name = 'cpu_usage_pct' AND ts >= unixepoch('now', '-24 hours') GROUP BY hour ORDER BY hour"
$Z history "SELECT process_name, ROUND(AVG(cpu), 1) AS avg_pct, ROUND(MAX(cpu), 1) AS peak_pct FROM (SELECT process_name, ts, SUM(value) AS cpu FROM metrics WHERE name = 'process_cpu_pct' AND ts >= unixepoch('now', 'localtime', 'start of day', 'utc') GROUP BY process_name, ts) GROUP BY process_name ORDER BY avg_pct DESC LIMIT 10"
$Z history "SELECT app_name, SUM(value) AS bytes FROM metrics WHERE name = 'srum_app_bytes_written_total' AND source = 'srum' AND ts >= unixepoch('now', '-24 hours') GROUP BY app_name ORDER BY bytes DESC LIMIT 10"
```
