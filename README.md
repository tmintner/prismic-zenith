# Stethos: AI-Powered System Monitor

Stethos is a cross-platform (macOS/Windows) monitor that lets you, or Claude, ask questions about your computer's behavior. Questions about the present are answered live from the OS. Stethos records a small history of what the OS doesn't keep (CPU, memory, per-process usage, network, disk space) in a local SQLite file, for questions about the past.

## Features

- **Live answers**: CPU, memory, top processes, volumes, network throughput and the OS logs are read from the OS when you ask, so they are never stale.
- **Logs straight from the OS**: the macOS unified log (`log show`) and the Windows Event Log keep their own history, so Stethos searches them on demand instead of copying them.
- **Lightweight history**: every 5 minutes (configurable) Stethos records CPU, memory, swap, per-process CPU and memory, network counters and volume usage, plus a folder size scan every 6 hours and SRUM per-app history on Windows. It all goes into one SQLite file, `stethos_history.db`, kept for 30 days by default. There are no database servers to install or run.
- **Claude Code skill**: Claude reads live data and history through a read-only API and does the analysis itself. No LLM provider or API key is needed for this.
- **Built-in LLM option**: `/query` and `/recommend` turn plain questions into a live request, a log search, or SQL over the history, using Anthropic Claude, Google Gemini, Ollama, or a built-in `llama.cpp` integration.
- **Configurable**: Fully manageable via `config.json`, flags, or environment variables.

## Components

1.  **The server (`stethos`)**: the background daemon. It records history, serves live data, and exposes the HTTP API. It is the only program to run. (Stethos was called Zenith before. On its first start, `stethos` renames existing `zenith_*` data files to `stethos_*`, so recorded history is kept.)
2.  **Claude Code skill** (`plugin/skills/stethos/`): lets Claude investigate the machine through the server's `/data` API.

---

## Installation & Setup

### 1. Prerequisites

- **Go 1.25+**: Required for building from source.
- No C toolchain is needed: the server is pure Go (SQLite via `modernc.org/sqlite`), and the Makefile builds it with `CGO_ENABLED=0`.

### 2. Configuration

Create a `config.json` in the root directory. You can use `config.json.example` as a template. Every field is optional; a missing file means all defaults.

```json
{
    "server_host": "localhost",
    "listen_address": "127.0.0.1",
    "server_port": 8080,
    "collect_interval": "5m",
    "history_db": "stethos_history.db",
    "history_retention": "30d",
    "disk_scan_interval": "6h",
    "llm_provider": "none",
    "ollama_host": "localhost",
    "ollama_port": 11434,
    "ollama_model": "qwen2.5-coder:7b",
    "llamacpp_host": "localhost",
    "llamacpp_port": 8081,
    "llamacpp_bin": "llama-server",
    "llamacpp_model": "./models/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
    "gemini_api_key": "YOUR_GEMINI_API_KEY_HERE",
    "claude_api_key": "YOUR_ANTHROPIC_API_KEY_HERE",
    "claude_model": "claude-sonnet-5-5",
    "claude_base_url": "",
    "claude_refusal_fallback": true
}
```

- `history_db` is the SQLite file for recorded samples. `history_retention` is how long samples are kept: a duration such as `30d` or `720h`. Older samples are deleted at startup and then hourly.
- `listen_address` sets which network interface `stethos` listens on. The default, `127.0.0.1`, accepts requests from this machine only. The server also rejects requests whose `Host` header isn't `localhost` or a loopback IP, which stops a web page from reaching it through DNS rebinding. Set it to `0.0.0.0` (or pass `-listen 0.0.0.0`) to accept connections from other machines. Leaving `listen_address` out of `config.json` gives you the local-only default.

Older `config.json` files with `metrics_*` and `logs_*` (VictoriaMetrics/VictoriaLogs) settings still load; those keys are ignored.

> [!TIP]
> If you set `"llm_provider": "llamacpp"` and leave the `llamacpp_model` field empty or pointing to a non-existent file, Stethos will automatically download the Qwen2.5-Coder-7B model on its first startup.

> [!TIP]
> You can also set `GEMINI_API_KEY` or `ANTHROPIC_API_KEY` as an environment variable to avoid storing keys in plain text. Environment variables take precedence over `config.json`.

#### Choosing an LLM Provider

By default the server runs without an LLM (`none`), which is all the Claude Code skill needs. To use `/query` and `/recommend`, set `llm_provider` in `config.json`, or override it at startup with `./bin/stethos -provider <name>`.

| Provider | `llm_provider` | Runs | Key settings |
|---|---|---|---|
| llama.cpp | `llamacpp` | Locally; the server starts `llama-server` itself | `llamacpp_bin`, `llamacpp_model`, `llamacpp_host`, `llamacpp_port` |
| Ollama | `ollama` | Locally, against an Ollama instance you run | `ollama_host`, `ollama_port`, `ollama_model` |
| Google Gemini | `gemini` | Cloud (`gemini-3-flash-preview`) | `gemini_api_key` or `GEMINI_API_KEY` |
| Anthropic Claude | `claude` | Cloud (defaults to Claude Sonnet, `claude-sonnet-5-5`) | `claude_api_key` or `ANTHROPIC_API_KEY`, `claude_model`, `claude_base_url`, `claude_refusal_fallback` |
| None (default) | `none` | No LLM. Collection, `/health`, `/feedback` and the `/data` API still work; `/query` and `/recommend` return HTTP 503 | — |

**Claude settings:**
- `claude_api_key`: your Anthropic API key. `ANTHROPIC_API_KEY` or the `-claude-key` flag override it. The server will not start with the `claude` provider unless a key is set.
- `claude_model`: the Claude model ID (default `claude-sonnet-5-5`).
- `claude_base_url`: leave empty to use Anthropic's API directly, or set it to a gateway/proxy URL.
- `claude_refusal_fallback`: if Claude declines a request on safety grounds, Anthropic's servers retry it on another model. This uses a beta API feature; set it to `false` if your gateway rejects beta features.

With a cloud provider, your questions and the data needed to answer them (process names, log lines, metric values) are sent to that provider. Use `llamacpp` or `ollama` to keep everything on your machine.

### 3. Build from Source

```bash
# Build stethos for macOS
make build-mac

# Build stethos for Windows (cross-compiles)
make build-windows
```

Binaries are written to `bin/`.

---

## Usage

### 1. Run Stethos

```bash
./bin/stethos

# Override the LLM provider for this run
./bin/stethos -provider claude
```

Many settings can also be overridden with flags (e.g. `-port`, `-interval`, `-history-db`, `-retention`, `-provider`, `-claude-model`); run `./bin/stethos -h` for the full list.

The first collection runs at startup. Per-process CPU is measured between two collections, so `process_cpu_pct` history starts with the second one.

Without admin rights, the server can't read usage for processes owned by other users (system daemons). Live process lists count them as `unreadable`.

### 2. Ask from Claude Code

The repository ships a Claude Code plugin in `plugin/`, holding the `stethos` skill (`plugin/skills/stethos/`; `.claude/skills/stethos` links to it so the skill also loads when you open Claude Code in this folder). With the skill, Claude reads live data and history from `stethos` and does the analysis itself, so the server's configured LLM is not used, and the server's default of no LLM (`"llm_provider": "none"`) is enough. Open Claude Code in this folder with `stethos` running and ask about your machine in plain words ("why is my Mac slow?", "what used the most memory today?"), or call it directly:

```text
/stethos Which processes had the highest CPU this afternoon?
/stethos now
```

The skill answers questions about the present from live data, reads logs live from the OS, and queries the history only when the question is about the past.

The skill uses `plugin/skills/stethos/scripts/stethos.sh` (bash + curl), which you can also run yourself (`stethos.sh` with no arguments lists its commands):

```bash
plugin/skills/stethos/scripts/stethos.sh now
plugin/skills/stethos/scripts/stethos.sh logs last=1h level=error stats=process
plugin/skills/stethos/scripts/stethos.sh history "SELECT process_name, MAX(value) FROM metrics WHERE name = 'process_memory_mb' AND ts >= unixepoch('now', '-24 hours') GROUP BY process_name ORDER BY 2 DESC LIMIT 10"
```

It reaches `http://localhost:8080` by default; set `STETHOS_SERVER` to read another machine. Because the server only accepts local requests by default, the simplest way to reach another machine is an SSH tunnel, which keeps that server local-only: run `ssh -L 8080:localhost:8080 windows11.local` and keep the default address. Alternatively, start that server with `listen_address` set to `0.0.0.0` and use `STETHOS_SERVER=http://windows11.local:8080`.

#### Installing the skill for all projects (Claude Code and the Claude Desktop Code tab)

Inside this repository the skill is available automatically. To use it from any folder, load the plugin for a session with `claude --plugin-dir ./plugin` (run from the repository root), or install the skill as a personal skill. A symlink keeps it up to date when you `git pull`:

```bash
ln -s "$(pwd)/plugin/skills/stethos" ~/.claude/skills/stethos
```

Run that from the repository root (or copy the folder instead of linking it). Check the plugin's structure with `claude plugin validate ./plugin`; `plugin/README.md` describes it for users of the plugin. Then start a new Claude Code session, or a new session in the Code tab of Claude Desktop, and ask about your machine or type `/stethos`. The skill uses `${CLAUDE_SKILL_DIR}` to find its script, so it works from any project.

The skill must run where `stethos` runs, because the server only accepts local requests. That's why it works in Claude Code and the Desktop app's Code tab, but not as a skill uploaded to Claude's Chat tab or claude.ai: those run in Anthropic's cloud sandbox, which can't reach `localhost` on your machine.

### 3. Ask the built-in LLM

With an LLM provider configured, post a question to `/query`. The model picks one request: `LIVE:` (current system state or top processes), `LOG:` (a live search of the OS log), or `SQL:` (a read-only query over the history). The server runs it and the model explains the result.

```bash
curl -s localhost:8080/query -d '{"query": "What was the average CPU usage today?"}'
curl -s localhost:8080/recommend
curl -s localhost:8080/feedback -d '{"interaction_id": 42, "feedback": 1}'   # 1 good, -1 bad
```

`/recommend` combines the live system state, top apps, the last hour's error counts and the last 24 hours of history, and asks the model for 3-5 recommendations. Every answer carries an interaction ID; rate it with `/feedback` so Stethos can track which generated requests worked (stored in `stethos_rl.db`).

#### Windows & SRUM Examples
Stethos on Windows collects historical data from the System Resource Usage Monitor (SRUM).

- **CPU Cycles**: "Show me CPU cycle time history for Chrome."
- **Disk I/O**: "What applications have high disk read/write bytes according to SRUM?"
- **Logs**: "Were there any 'Error' level events in the System log in the last 10 minutes?"

---

## HTTP API

Default port 8080, JSON bodies:

| Endpoint | Method | Request | Response |
|---|---|---|---|
| `/query` | POST | `{"query": "..."}` | `{"interaction_id": 42, "answer": "..."}` |
| `/recommend` | GET or POST | none | `{"interaction_id": 42, "answer": "..."}` |
| `/feedback` | POST | `{"interaction_id": 42, "feedback": 1}` (`1` good, `-1` bad) | `{"status": "ok"}` |
| `/health` | any | none | `{"status": "ok"}` (no LLM or database call) |

Failed queries and recommendations still return HTTP 200, with the message in an `error` field instead of `answer`.

The read-only data API answers without calling the LLM:

| Endpoint | Parameters | Notes |
|---|---|---|
| `/data/live/system` | `sample` (1s) | CPU %, load, memory, swap, uptime, volumes, network throughput per interface |
| `/data/live/processes` | `sort` (`cpu`/`memory`), `limit` (15), `name`, `by` (`pid`/`name`), `sample` (1s) | Top processes over a short sample; `by=name` sums an app's processes |
| `/data/live/logs` | `last` (15m) or `start`/`end`, `level`, `process`, `subsystem`, `category`, `contains`, `predicate` (macOS), `channel` (Windows), `limit` (100, max 5000), `stats`, `timeout` (60s, max 5m) | The OS log, newest first; `stats=process\|subsystem\|category\|level` counts instead of listing. Window at most 7 days |
| `/data/history/sql` | `q`, `limit` (1000, max 20000) | One read-only `SELECT`/`WITH` over the history (GET, or POST with the SQL as the body); returns `{columns, rows, truncated}` |
| `/data/history/names` | none | Recorded metric names with sample counts and first/last sample time |
| `/data/schema` | none | Endpoints, recorded metrics, the SQL view, and tips |
| `/data/disk/scan` | none | Latest folder scan report (JSON); 404 until the first scan finishes |

Times take `now`, a duration before now (`2h`, `30m`, `7d`), unix seconds, RFC3339, or local `YYYY-MM-DD HH:MM`.

History SQL runs on a read-only SQLite connection, and only single `SELECT`/`WITH` statements are accepted.

> [!WARNING]
> The server has no authentication. By default it listens on `127.0.0.1` only. If you set `listen_address` to `0.0.0.0`, anyone who can reach port 8080 can read your system data, including log messages, and with a cloud provider use your API credit, so do that only on a trusted network or behind a firewall.

---

## Recorded History

History lives in `stethos_history.db`. The `metrics` view has one row per sample: `name, ts, time, value, labels, process_name, pid, app_name, user_name, source, interface, mountpoint, path, category, root`. `ts` is unix seconds, `time` is local time text, and `labels` is the full JSON label object. The base tables are `series(id, name, labels)` and `samples(series_id, ts, value)`.

### Recorded Metrics
- `cpu_usage_pct`: Overall system CPU usage.
- `memory_used_mb` / `memory_free_mb` / `swap_used_mb`: System memory (free means available without swapping).
- `process_cpu_pct`: Per-process CPU, percent of one core averaged since the previous collection (labels: `pid`, `process_name`).
- `process_memory_mb`: Per-process resident memory (labels: `pid`, `process_name`). Processes are recorded when they use at least 50 MB or 1% CPU.
- `network_bytes_sent_total` / `network_bytes_received_total`: Bytes per network interface since boot (label: `interface`).
- `disk_total_bytes` / `disk_used_bytes` / `disk_free_bytes` / `disk_used_pct`: Space on each mounted volume (labels: `mountpoint`, `device`, `fstype`).
- `folder_size_bytes` / `folder_file_count`: The largest folders from the folder scan (labels: `path`, `root`, `depth`, and `category` for known cleanup targets).
- `large_file_bytes`: The largest files from the folder scan (label: `path`).
- `cleanup_candidate_bytes`: Caches, `node_modules`, Xcode DerivedData and simulators, the Trash, Downloads and similar folders worth reviewing (labels: `path`, `category`).
- `disk_scan_bytes` / `disk_scan_files` / `disk_scan_errors` / `disk_scan_duration_seconds`: Folder scan totals per root.
- `srum_app_cycle_time_total` (plus `srum_app_foreground_cycle_time_total` / `srum_app_background_cycle_time_total`): (Windows) CPU cycles per app (labels: `app_name`, `user_name`, `source`).
- `srum_app_bytes_read_total` / `srum_app_bytes_written_total`: (Windows) Disk I/O per app (labels: `app_name`, `user_name`, `source`).
- `srum_app_duration_ms`: (Windows) Uptime of each live process.

#### Folder scan

Every `disk_scan_interval` (default `6h`; `"off"` disables it), and once at startup, Stethos walks the folders in `disk_scan_paths` (default: your home folder). It records:
- the `disk_scan_top` (100) largest folders down to `disk_scan_depth` (3) levels,
- the 50 largest files of at least `disk_scan_min_file_mb` (256 MB),
- cleanup candidates of 50 MB or more at any depth, each with a hint on how to clear it.

The scan never follows symlinks or crosses into other volumes, and sizes are the space actually used on disk. The latest report is saved to `stethos_disk_scan.json` and served at `/data/disk/scan`, which is what the Claude skill's `disk` command reads. Stethos only reports; it never deletes anything.

On macOS, folders protected by privacy settings (Mail, Messages, Safari and others) can't be read unless the app running `stethos` (for example Terminal) has **Full Disk Access** in System Settings → Privacy & Security. macOS may also ask for access to Desktop, Documents and Downloads the first time. Unreadable folders are counted in `disk_scan_errors`.

#### SRUM (Windows)

SRUM samples carry the label `source = 'srum'`. Each one is the usage during one SRUM period (about an hour), stored at the time Windows recorded it, so `SUM` them for totals, e.g. `SELECT app_name, SUM(value) FROM metrics WHERE name = 'srum_app_bytes_written_total' AND source = 'srum' AND ts >= unixepoch('now', '-30 days') GROUP BY app_name ORDER BY 2 DESC LIMIT 10`. The live per-process disk counters collected every 5 minutes share the `srum_app_bytes_*` names but have no `source` label. Stethos reads SRUDB.dat on every `collect_interval` and records the newest SRUM row it has ingested in `stethos_srum_state.json`, so each run only adds new rows; delete that file to re-import everything. The state also holds the file's modification time, so runs skip the VSS copy while SRUDB.dat is unchanged (with a full read at least hourly).

Windows only writes SRUM rows when it flushes, about once an hour, so the most recent hour isn't in SRUM yet. For that period use the live data (`/data/live/processes`). Stethos doesn't read pending SRUM data from the registry: current Windows keeps it in memory, and the older registry cache (`SRUM\Extensions\{GUID}\RecordSets`) has no public format. A probe logs any `RecordSets` values it finds (names, types and sizes only, no metrics). See [docs/srum-registry.md](docs/srum-registry.md) for the research.

### Logs

Stethos doesn't store logs. `/data/live/logs` reads them from the OS on each request:

- **macOS**: `log show --style ndjson` with a predicate built from the filters (`level=error` becomes `messageType == error OR messageType == fault`, `process=kernel` becomes `process ==[c] "kernel"`, and so on), or your own `predicate`. An hour of errors and faults typically takes a few seconds; unfiltered windows of more than a few minutes can be very large, so filter or use `stats`.
- **Windows**: the Event Log through `EvtQuery`, System and Application channels by default, with messages rendered from each provider's message table.

How far back logs go depends on the OS's own retention: macOS keeps errors for days but drops lower levels sooner, and each Windows channel is capped by size.

Upgrading from a version that used VictoriaMetrics and VictoriaLogs: their data isn't migrated. You can delete the `vm-data/` and `vlogs-data/` folders and uninstall `victoria-metrics` and `victoria-logs`.

### Windows Testing (UTM)
If you have a UTM VM named `Windows11`, you can use the integrated UTM skill to automate testing.
Check `.agents/skills/utm-testing/SKILL.md` for more details on how to start the VM and run the test suite remotely.
