---
name: zenith
description: Investigate this machine's performance and health from the metrics and logs the Zenith server collects — CPU, memory, per-process usage, network, disk space and the largest folders and files, system logs and errors, and (on Windows) SRUM per-app history. Use when the user asks things like "why is my machine slow", "what used the most CPU/memory/network today", "my disk is full, what can I clean up", "what's taking up space", "any errors in the logs in the last hour", or wants health recommendations.
argument-hint: "<question about this machine> | snapshot"
allowed-tools: Bash(${CLAUDE_SKILL_DIR}/scripts/zenith.sh:*), Bash(bash ${CLAUDE_SKILL_DIR}/scripts/zenith.sh:*)
---

# Zenith system telemetry

`zenith-server` collects metrics (VictoriaMetrics) and logs (VictoriaLogs) from
this machine every few minutes. This skill reads that raw data through the
server's read-only `/data` API, and **you** do the analysis: write the
MetricsQL/LogsQL, run it, look at the numbers, follow up, and explain. The
server makes no LLM call for these requests.

Run the helper by its full path (it works from any folder):

```bash
${CLAUDE_SKILL_DIR}/scripts/zenith.sh <command> [args]
```

| Command | Returns |
|---|---|
| `health` | `{"status": "ok"}` if the server is up |
| `schema` | Every metric (labels, unit, cadence, platform), log field, and query tips |
| `snapshot` | CPU, memory, top processes, and recent error logs in one go |
| `disk` | Volume sizes and free space, plus the latest folder scan: largest folders and files, cleanup candidates with hints |
| `metrics '<MetricsQL>' [time]` | Instant query, Prometheus JSON (`data.result[].metric` / `.value`) |
| `range '<MetricsQL>' [start] [end] [step]` | Time series (`.values`); defaults: last 1h, 5m step |
| `names` | Metric names that actually have data on this host |
| `labels <label> [match]` | Values of a label, e.g. `labels process_name process_cpu_pct` |
| `logs '<LogsQL>' [limit] [start] [end]` | NDJSON, one entry per line; defaults: last 24h, 200 lines (max 5000) |
| `fields <field> ['<LogsQL>']` | Distinct values of a log field with hit counts |

Times may be `now`, relative (`2h`, `-30m`, `168h` — no `d` unit), unix
seconds, or RFC3339.

The server only accepts requests from its own machine by default
(`listen_address` is `127.0.0.1`). To read another machine, the user can open
an SSH tunnel (`ssh -L 8080:localhost:8080 windows11.local`) and you keep the default
address. Or, if that server was started with `listen_address` set to `0.0.0.0`,
set `ZENITH_SERVER` (e.g. `http://windows11.local:8080`). A 403 response means
the request didn't look local: use `localhost` or `127.0.0.1` in the address.

## Workflow

1. Run `health`. Exit code 2 means the server is not running or not
   installed: tell the user. Zenith needs `zenith-server` running on this
   same machine. It is built from https://github.com/tmintner/prismic-zenith
   (`make build-mac` or `make build-windows`, then `./bin/zenith-server`;
   the README there has the full setup). If you are running in a cloud
   environment rather than on the user's own computer (for example a
   claude.ai chat), `localhost` is not their machine: say that Zenith only
   works in Claude Code on the computer that runs `zenith-server`, and stop.
   Don't
   start it yourself unless asked; it runs indefinitely, so if asked, run it
   in the background. The skill needs no LLM provider, and the server
   starts without one by default; if the user's `config.json` sets another
   `llm_provider`, `-provider none` skips starting or downloading a local
   model. A "no /data API" error means the running binary is older
   than this skill: it needs a rebuild and restart.
2. The first time in a conversation, run `schema` (and `names` if you need to
   know which metrics exist here — Windows-only `srum_*` metrics are absent on
   macOS). Don't guess metric or field names.
3. For broad questions ("why is it slow?", "how's my machine?", health
   recommendations) start with `snapshot`, then drill into whatever stands
   out. For specific questions go straight to targeted queries.
4. Prefer aggregation in the query over pulling raw data: `topk`,
   `avg_over_time`, `max_over_time`, `sum by (...)` in MetricsQL;
   `| stats by (...) count()`, `| sort`, `| limit`, `| fields` in LogsQL. Use
   `range` when the shape over time matters (spikes, trends, "since
   this morning").
5. If a query errors, read the error (it comes straight from VictoriaMetrics
   or VictoriaLogs), fix the syntax, and retry. Empty results usually mean the
   window is too short for the 5-minute sampling, a wrong label value (check
   with `labels`), or a metric that isn't collected on this platform.
6. Answer from the data only: cite the actual numbers, process names and time
   ranges you saw, say what you queried, and say plainly when there is no data.
   Never invent values. Recommendations should point at specific processes or
   errors you found.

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
Downloads and large personal files as "review", not "safe to delete". For
trends ("what grew this week"), use `range 'folder_size_bytes{path="..."}'
168h now 6h` or `last_over_time(folder_size_bytes[7h])` (scan metrics arrive
only every few hours, so short windows miss them). Sizes are bytes: convert
to GB (1e9) when you report them.

## Query notes

- Samples arrive every 5 minutes, so use windows of at least `[10m]` in range
  functions; `last_over_time(m[10m])` is the "current" value.
- Regex label matches (`=~`) must match the whole value: use
  `{process_name=~"(?i).*chrome.*"}`, not `"(?i)chrome"`.
- `process_*` metrics have one series per `pid`, so an app with several
  processes (Chrome helpers) or one that restarted shows up several times.
  Group with `sum by (process_name) (...)` for per-app totals.
- Right after the server starts, instant queries can come back empty for about
  30 seconds (VictoriaMetrics hides the newest samples that long). Wait and
  retry before concluding there's no data. History only covers the time the
  server has been running.
- `process_*` metrics on macOS only include processes using more than 50 MB RSS.
- SRUM rows (`source="srum"`, Windows) each hold about one hour of usage:
  total them with `sum_over_time(m{source="srum"}[24h])`, grouped with
  `sum by (app_name) (...)`. CPU values are cycle counts, not percentages, so
  compare apps relative to each other. Windows only writes SRUM rows when it
  flushes (about hourly), so the latest hour isn't in SRUM yet: for "right now"
  use the live `process_*` metrics, and the live `srum_app_bytes_*` counters
  (no `source` label) with `increase(...[1h])`. Don't add those to SRUM sums;
  they cover the same usage. There is no `source="srum_registry"` data.
- `srum_network_bytes_*_total` (without `source`) are live cumulative
  counters: use `increase(m[1h])` or `rate(m[10m])`.
- LogsQL: `field:value`, `field:"exact phrase"`, `AND`/`OR`/`NOT`, time filter
  `_time:1h`. Word matches are case-sensitive; use `i(...)` for case-insensitive,
  e.g. `messageType:i(error)`. macOS levels are `Default`, `Info`, `Debug`,
  `Error`, `Fault`.
- Log text is in `_msg`, which plain filters search (`"link down"`,
  `i(timeout)`), and `_time` is the OS event time. Trim output with
  `| fields _time, processName, messageType, _msg`.
- Entries stored before the ingestion fix have a `missing _msg field`
  placeholder in `_msg`, the text in `eventMessage`, the ingestion time in
  `_time` and the OS time in `timestamp`. If results look thin across older
  data, also try `eventMessage:"..."`.

## Examples

```bash
Z=${CLAUDE_SKILL_DIR}/scripts/zenith.sh
$Z metrics 'topk(5, max_over_time(process_cpu_pct[1h]))'
$Z range 'cpu_usage_pct' 6h now 10m
$Z metrics 'topk(10, avg_over_time(process_memory_mb{process_name=~"(?i).*chrome.*"}[1h]))'
$Z logs '_time:15m messageType:i(error)' 50
$Z logs '_time:24h messageType:i(fault) | stats by (processName) count() hits | sort by (hits desc) | limit 10'
$Z fields processName '_time:1h messageType:i(error)'
$Z metrics 'topk(10, sum by (app_name) (sum_over_time(srum_app_bytes_written_total{source="srum"}[24h])))'
```
