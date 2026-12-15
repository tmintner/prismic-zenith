# Zenith: AI-Powered System Monitor

Zenith is a cross-platform (macOS/Windows) AI agent that monitors your system and allows you to ask questions about its behavior using natural language. It collects metrics and logs into a high-performance time-series backend and uses LLMs to interpret your queries.

## Features

- **Continuous Monitoring**: Automatically collects system metrics and logs at configurable intervals (default: 5 minutes).
- **Cross-Platform Support**:
    - **macOS**: Unified Logging via `log show` and `top` replacement using `gopsutil`.
    - **Windows**: Native Event Logs (`EvtQuery`) and SRUM parsing using direct ESE database access.
- **AI-Driven Analysis**: Translates natural language questions into MetricsQL (for metrics) or LogSQL (for logs) using Anthropic Claude, Google Gemini, Ollama, or a built-in `llama.cpp` integration.
- **System Recommendations**: Proactively analyzes system health (CPU, Memory, error logs) to provide actionable optimization tips.
- **High-Performance Storage**: Uses **VictoriaMetrics** for metrics and **VictoriaLogs** for log entries.
- **Zero-Setup AI**: The `llama.cpp` provider automatically downloads a default model (Qwen2.5-Coder-7B) on first run if you don't provide your own, allowing for immediate offline analysis without complex setup.
- **Configurable**: Fully manageable via `config.json` or environment variables.

## Components

1.  **Zenith Server (`zenith-server`)**: The background daemon responsible for data collection and exposing the query API.
2.  **Zenith CLI (`zenith-cli`)**: A command-line tool to query the system state.
3.  **VictoriaMetrics & VictoriaLogs**: The backend databases for storing system data.

---

## Installation & Setup

### 1. Prerequisites

- **Go 1.25+**: Required for building from source.
- No C toolchain is needed: the server and CLI are pure Go, and the Makefile builds them with `CGO_ENABLED=0`.
- **VictoriaMetrics**: [Download](https://victoriametrics.com/limited-binaries/) or install via Homebrew: `brew install victoria-metrics`.
- **VictoriaLogs**: [Download](https://docs.victoriametrics.com/victorialogs/) or install via Homebrew: `brew install victoria-logs`.

### 2. Configuration

Create a `config.json` in the root directory. You can use `config.json.example` as a template:

```json
{
    "server_host": "localhost",
    "listen_address": "127.0.0.1",
    "server_port": 8080,
    "metrics_host": "localhost",
    "metrics_port": 8428,
    "logs_host": "localhost",
    "logs_port": 9428,
    "ollama_host": "localhost",
    "ollama_port": 11434,
    "metrics_bin": "/opt/homebrew/bin/victoria-metrics",
    "logs_bin": "/opt/homebrew/bin/victoria-logs",
    "metrics_data": "./vm-data",
    "logs_data": "./vlogs-data",
    "llm_provider": "none",
    "ollama_model": "qwen2.5-coder:7b",
    "llamacpp_host": "localhost",
    "llamacpp_port": 8081,
    "llamacpp_bin": "llama-server",
    "llamacpp_model": "./models/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
    "collect_interval": "5m",
    "gemini_api_key": "YOUR_GEMINI_API_KEY_HERE",
    "claude_api_key": "YOUR_ANTHROPIC_API_KEY_HERE",
    "claude_model": "claude-sonnet-5-5",
    "claude_base_url": "",
    "claude_refusal_fallback": true
}
```

`listen_address` sets which network interface `zenith-server` and the VictoriaMetrics/VictoriaLogs processes it starts listen on. The default, `127.0.0.1`, accepts requests from this machine only. The server also rejects requests whose `Host` header isn't `localhost` or a loopback IP, which stops a web page from reaching it through DNS rebinding. Set it to `0.0.0.0` (or pass `-listen 0.0.0.0`) to accept connections from other machines, for example to run the CLI against a Windows VM. Leaving `listen_address` out of `config.json` gives you the local-only default.

> [!TIP]
> If you set `"llm_provider": "llamacpp"` and leave the `llamacpp_model` field empty or pointing to a non-existent file, Zenith will automatically download the Qwen2.5-Coder-7B model on its first startup.

> [!TIP]
> You can also set `GEMINI_API_KEY` or `ANTHROPIC_API_KEY` as an environment variable to avoid storing keys in plain text. Environment variables take precedence over `config.json`.

#### Choosing an LLM Provider

By default the server runs without an LLM (`none`), which is all the Claude Code skill needs. To use the CLI's questions or `recommend`, set `llm_provider` in `config.json`, or override it at startup with `./bin/zenith-server -provider <name>`.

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

With a cloud provider, your questions and the metrics and log data needed to answer them are sent to that provider. Use `llamacpp` or `ollama` to keep everything on your machine.

If you only use the Claude Code skill, keep the default `none`. The skill does its own analysis, so the server doesn't need to download a model, run `llama-server`, or hold an API key. The CLI's questions and `recommend` need a provider.

### 3. Build from Source

Using the provided Makefile is the easiest way to build for your platform:

```bash
# Build both binaries for macOS (server and CLI)
make build-mac

# Build both binaries for Windows
make build-windows

# Build individual targets
make build-server-mac
make build-cli-mac
```

Binaries are written to `bin/`.

---

## Usage

### 1. Start Backends

Ensure VictoriaMetrics and VictoriaLogs are running. If paths are correctly set in `config.json`, Zenith handles this, but you can also run them manually:

```bash
# VictoriaMetrics
victoria-metrics -storageDataPath ./vm-data -httpListenAddr :8428

# VictoriaLogs
victoria-logs -storageDataPath ./vlogs-data -httpListenAddr :9428
```

### 2. Run Zenith Server

```bash
./bin/zenith-server

# Override the LLM provider for this run
./bin/zenith-server -provider claude
```

Many settings can also be overridden with flags (e.g. `-port`, `-interval`, `-provider`, `-claude-model`); run `./bin/zenith-server -h` for the full list.

### 3. Query via CLI

Use the CLI to ask questions about your system.

```bash
# Using default server address (from config.json)
./bin/zenith-cli "What was the average CPU usage in the last hour?"

# Specifying server address as the first positional argument
./bin/zenith-cli localhost:8080 "What was the average CPU usage in the last hour?"

# Using a full URL as a positional argument
./bin/zenith-cli http://192.168.1.5:8080 recommend
```

### 4. System Recommendations

Zenith can proactively analyze your system's metrics and logs to provide recommendations.

```bash
./bin/zenith-cli recommend
```

**Example Output:**
> --- Zenith Recommendations ---
> Based on the current system state:
> 1. **High CPU Usage**: The process 'Browser' is consuming 25% CPU. Consider closing unused tabs.
> 2. **Memory Pressure**: Global memory usage is at 85%. You may experience slowdowns.
> 3. **Error Alerts**: Found 3 Disk I/O errors in the last hour. A hardware check is recommended.

### 5. Feedback

Each answer includes an interaction ID. Rate it so Zenith can track which generated queries worked:

```bash
./bin/zenith-cli --id 42 --feedback good   # or: bad
```

### 6. Ask from Claude Code

The repository ships a Claude Code plugin in `plugin/`, holding the `zenith` skill (`plugin/skills/zenith/`; `.claude/skills/zenith` links to it so the skill also loads when you open Claude Code in this folder). With the skill, Claude reads the raw metrics and logs from `zenith-server`, writes its own MetricsQL/LogsQL, and does the analysis itself, so the server's configured LLM is not used, and the server's default of no LLM (`"llm_provider": "none"`) is enough. Open Claude Code in this folder with `zenith-server` running and ask about your machine in plain words ("why is my Mac slow?", "what used the most memory in the last hour?"), or call it directly:

```text
/zenith Which processes had the highest CPU this afternoon?
/zenith snapshot
```

The skill uses `plugin/skills/zenith/scripts/zenith.sh` (bash + curl), which you can also run yourself (`zenith.sh` with no arguments lists its commands). It reaches `http://localhost:8080` by default; set `ZENITH_SERVER` to read another machine. Because the server only accepts local requests by default, the simplest way to reach another machine is an SSH tunnel, which keeps that server local-only: run `ssh -L 8080:localhost:8080 windows11.local` and keep the default address. Alternatively, start that server with `listen_address` set to `0.0.0.0` and use `ZENITH_SERVER=http://windows11.local:8080`.

#### Installing the skill for all projects (Claude Code and the Claude Desktop Code tab)

Inside this repository the skill is available automatically. To use it from any folder, load the plugin for a session with `claude --plugin-dir ./plugin` (run from the repository root), or install the skill as a personal skill. A symlink keeps it up to date when you `git pull`:

```bash
ln -s "$(pwd)/plugin/skills/zenith" ~/.claude/skills/zenith
```

Run that from the repository root (or copy the folder instead of linking it). Check the plugin's structure with `claude plugin validate ./plugin`; `plugin/README.md` describes it for users of the plugin. Then start a new Claude Code session, or a new session in the Code tab of Claude Desktop, and ask about your machine or type `/zenith`. The skill uses `${CLAUDE_SKILL_DIR}` to find its script, so it works from any project.

The skill must run where `zenith-server` runs, because the server only accepts local requests. That's why it works in Claude Code and the Desktop app's Code tab, but not as a skill uploaded to Claude's Chat tab or claude.ai: those run in Anthropic's cloud sandbox, which can't reach `localhost` on your machine.

#### Windows & SRUM Examples
Zenith on Windows collects historical data from the System Resource Usage Monitor (SRUM).

- **Network Usage**: "Which application has used the most network bytes historically?"
- **CPU Cycles**: "Show me CPU cycle time history for Chrome."
- **Disk I/O**: "What applications have high disk read/write bytes according to SRUM?"
- **Logs**: "Were there any 'Error' level events in the System log in the last 10 minutes?"

---

## HTTP API

`zenith-cli` talks to `zenith-server` over HTTP with JSON bodies (default port 8080):

| Endpoint | Method | Request | Response |
|---|---|---|---|
| `/query` | POST | `{"query": "..."}` | `{"interaction_id": 42, "answer": "..."}` |
| `/recommend` | GET or POST | none | `{"interaction_id": 42, "answer": "..."}` |
| `/feedback` | POST | `{"interaction_id": 42, "feedback": 1}` (`1` good, `-1` bad) | `{"status": "ok"}` |
| `/health` | any | none | `{"status": "ok"}` (no LLM or database call) |

The read-only data API returns stored metrics and logs without calling the LLM. Every endpoint is GET with query parameters, and the responses come from VictoriaMetrics (Prometheus-style JSON) or VictoriaLogs (NDJSON) unchanged:

| Endpoint | Parameters | Notes |
|---|---|---|
| `/data/schema` | none | Collected metrics, labels, log fields and query tips |
| `/data/metrics/query` | `query`, `time`, `step` | Instant MetricsQL query; `step` defaults to `4200` |
| `/data/metrics/query_range` | `query`, `start`, `end`, `step` | Defaults to the last hour at a 5m step |
| `/data/metrics/names` | `start`, `end` | Metric names that have data |
| `/data/metrics/label_values` | `label`, `match`, `start`, `end` | e.g. `label=process_name` |
| `/data/logs/query` | `query`, `start`, `end`, `limit` | LogsQL; last 24h unless the query has a `_time:` filter; `limit` defaults to 200 (max 5000) |
| `/data/logs/field_values` | `field`, `query`, `start`, `end`, `limit` | Distinct values of a log field |
| `/data/disk/scan` | none | Latest folder scan report (JSON); 404 until the first scan finishes |

`start`, `end` and `time` take unix seconds, RFC3339, `now`, or a duration before now such as `2h` or `-30m`.

Failed queries and recommendations still return HTTP 200, with the message in an `error` field instead of `answer`.

> [!WARNING]
> The server has no authentication. By default it and its databases listen on `127.0.0.1` only. If you set `listen_address` to `0.0.0.0`, anyone who can reach the ports (8080, 8428, 9428) can read your system data and, with a cloud provider, use your API credit, so do that only on a trusted network or behind a firewall.

---

## System Metrics & Logs

### Available Metrics
- `cpu_usage_pct`: Overall system CPU usage.
- `memory_used_mb` / `memory_free_mb`: System memory stats.
- `process_cpu_pct`: Per-process CPU usage (labels: `pid`, `process_name`).
- `process_memory_mb`: Per-process memory usage (labels: `pid`, `process_name`).
- `srum_network_bytes_sent_total` / `srum_network_bytes_received_total`: (Windows) Network interface stats.
- `srum_app_cycle_time_total` (plus `srum_app_foreground_cycle_time_total` / `srum_app_background_cycle_time_total`): (Windows) CPU cycles per app (labels: `app_name`, `user_name`).
- `srum_app_bytes_read_total` / `srum_app_bytes_written_total`: (Windows) Disk I/O per app (labels: `app_name`, `user_name`).
- `disk_total_bytes` / `disk_used_bytes` / `disk_free_bytes` / `disk_used_pct`: Space on each mounted volume, every collection (labels: `mountpoint`, `device`, `fstype`).
- `folder_size_bytes` / `folder_file_count`: The largest folders from the folder scan (labels: `path`, `root`, `depth`, and `category` for known cleanup targets).
- `large_file_bytes`: The largest files from the folder scan (label: `path`).
- `cleanup_candidate_bytes`: Caches, `node_modules`, Xcode DerivedData and simulators, the Trash, Downloads and similar folders worth reviewing (labels: `path`, `category`).
- `disk_scan_bytes` / `disk_scan_files` / `disk_scan_errors` / `disk_scan_duration_seconds`: Folder scan totals per root.

#### Folder scan

Every `disk_scan_interval` (default `6h`; `"off"` disables it), and once at startup, Zenith walks the folders in `disk_scan_paths` (default: your home folder). It records:
- the `disk_scan_top` (100) largest folders down to `disk_scan_depth` (3) levels,
- the 50 largest files of at least `disk_scan_min_file_mb` (256 MB),
- cleanup candidates of 50 MB or more at any depth, each with a hint on how to clear it.

The scan never follows symlinks or crosses into other volumes, and sizes are the space actually used on disk. The latest report is saved to `zenith_disk_scan.json` and served at `/data/disk/scan`, which is what the Claude skill's `disk` command reads. Zenith only reports; it never deletes anything.

On macOS, folders protected by privacy settings (Mail, Messages, Safari and others) can't be read unless the app running `zenith-server` (for example Terminal) has **Full Disk Access** in System Settings → Privacy & Security. macOS may also ask for access to Desktop, Documents and Downloads the first time. Unreadable folders are counted in `disk_scan_errors`.

SRUM samples carry the label `source="srum"`. Each one is the usage during one SRUM period (about an hour), stored at the time Windows recorded it. Use `sum_over_time(...[30d])` for totals, e.g. `topk(10, sum by (app_name) (sum_over_time(srum_app_bytes_written_total{source="srum"}[30d])))`. The live per-process disk counters collected every 5 minutes share the `srum_app_bytes_*` names but have no `source` label. Zenith reads SRUDB.dat on every `collect_interval` and records the newest SRUM row it has ingested in `zenith_srum_state.json`, so each run only adds new rows; delete that file to re-import everything. The state also holds the file's modification time, so runs skip the VSS copy while SRUDB.dat is unchanged (with a full read at least hourly).

Windows only writes SRUM rows when it flushes, about once an hour, so the most recent hour isn't in SRUM yet. For that period use the live metrics (`process_*`, and the `srum_app_bytes_*` counters without a `source` label). Don't add them to SRUM totals for the same period, since they measure the same usage. Zenith doesn't read pending SRUM data from the registry: current Windows keeps it in memory, and the older registry cache (`SRUM\Extensions\{GUID}\RecordSets`) has no public format. A probe logs any `RecordSets` values it finds (names, types and sizes only, no metrics). See [docs/srum-registry.md](docs/srum-registry.md) for the research.

### Log Schema
Logs are ingested into VictoriaLogs with the following fields:
- `_time`: Event time as reported by the OS.
- `processName`: Source of the log (e.g., ProviderName on Windows).
- `messageType`: Log level (`Default`/`Info`/`Debug`/`Error`/`Fault` on macOS, `info`/`warning`/`error`/`critical` on Windows).
- `_msg`: The actual log content.

Entries stored by older versions have a placeholder in `_msg` with the text in `eventMessage`, and the ingestion time in `_time` with the event time in `timestamp`.

### Windows Testing (UTM)
If you have a UTM VM named `Windows11`, you can use the integrated UTM skill to automate testing.
Check `.agents/skills/utm-testing/SKILL.md` for more details on how to start the VM and run the test suite remotely.
