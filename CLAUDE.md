# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Build Commands

```bash
# Build both binaries for macOS (output to bin/)
make build-mac

# Build for Windows (cross-compile)
make build-windows

# Build individual targets
make build-server-mac
make build-cli-mac

# Clean binaries
make clean
```

The server and CLI are pure Go (`modernc.org/sqlite`, macOS logs via `log show`), and the Makefile builds them with `CGO_ENABLED=0`, so they need no C toolchain. Keep them free of cgo dependencies. Tests run without cgo too: `CGO_ENABLED=0 go test ./...`. Never compile an API key into a binary: provider keys come only from `config.json` or environment variables at runtime.

## Running Tests

```bash
# Run all tests
go test ./...

# Run tests in a specific package
go test ./pkg/db/...

# Run a single test
go test ./pkg/db/ -run TestVictoriaDB_QueryLogs
```

Tests use `httptest.NewServer` to mock the VictoriaMetrics/VictoriaLogs HTTP APIs — no live backends needed.

## Running the System

1. Copy `config.json.example` to `config.json` and fill in paths/keys.
2. Start the server (it auto-launches VictoriaMetrics and VictoriaLogs as subprocesses):
   ```bash
   ./bin/zenith-server
   ```
3. Query via CLI:
   ```bash
   ./bin/zenith-cli "What was the average CPU usage in the last hour?"
   ./bin/zenith-cli recommend
   ./bin/zenith-cli --id 42 --feedback good
   ```

## Architecture

### Two Binaries

- **`cmd/zenith-server`** — Background daemon. Starts VictoriaMetrics and VictoriaLogs as child processes, runs a scheduler that collects metrics/logs every 5 minutes (SRUM too on Windows), and exposes an HTTP API on port 8080.
- **`cmd/zenith-cli`** — Thin CLI client. Sends natural language queries to the server and prints results. Supports `recommend` and `--feedback` subcommands.

### HTTP API (zenith-server)

| Endpoint | Method | Description |
|---|---|---|
| `/query` | POST | Natural language → LLM → MetricsQL/LogsQL → results |
| `/recommend` | GET/POST | Proactive system health recommendations |
| `/feedback` | POST | Submit `good`/`bad` feedback on an interaction ID |
| `/health` | any | Liveness check, no LLM/DB call |
| `/data/...` | GET | Read-only raw data API (`pkg/dataapi`): schema, MetricsQL instant/range queries, metric names, label values, LogsQL queries, log field values. No LLM involved. |

### Claude Code Skill

`plugin/` is a Claude Code plugin (manifest in `plugin/.claude-plugin/plugin.json`, its own `README.md` and `LICENSE`) holding the skill in `plugin/skills/zenith/`; `.claude/skills/zenith` is a symlink to it, so edit the files under `plugin/`. Keep everything the plugin uses inside `plugin/`, raise `version` in `plugin.json` with each plugin release, and run `claude plugin validate ./plugin` after changing it. The skill lets Claude Code investigate the machine using the `/data` API. Claude writes the MetricsQL/LogsQL and does the analysis itself, so the server's LLM isn't used. `SKILL.md` tells Claude when and how to use it; `scripts/zenith.sh` wraps the endpoints with curl (`health`, `schema`, `snapshot`, `metrics`, `range`, `names`, `labels`, `logs`, `fields`) and honors `ZENITH_SERVER` / `ZENITH_TIMEOUT`. `pkg/dataapi/schema.go` describes what the collectors write. Keep it, `SKILL.md` and the `snapshot` queries in sync when metrics or log fields change.

`InsertLog`/`InsertLogs` post with `_msg_field=eventMessage&_time_field=timestamp`, so `_msg` holds the message text and `_time` the OS event time (VictoriaLogs consumes both source fields, so `eventMessage`/`timestamp` don't appear on new entries). Timestamps are normalized to RFC 3339 first; an unparseable one is cleared, so the entry gets the ingestion time instead of being dropped. Entries stored before this change still have a placeholder in `_msg`, the text in `eventMessage`, the ingestion time in `_time` and the OS time in `timestamp`. `QueryLogs` defaults to the last 24h through the `start` parameter (not by editing the query), so LogsQL with pipes works; a query with its own `_time:` filter keeps it.

### LLM Query Flow

The LLM (`pkg/gemini`, `pkg/claude`, `pkg/ollama`, or `pkg/llamacpp`) translates a natural language query into a single line prefixed with either `METRIC:` or `LOG:`. The server strips the prefix and routes to `VictoriaDB.QueryMetrics()` or `VictoriaDB.QueryLogs()` accordingly. Failed queries are retried up to 3 times. All interactions are logged to `zenith_rl.db` (SQLite) for feedback tracking.

### Key Packages

- **`pkg/config`** — Loads `config.json` with OS-aware defaults. Missing file is non-fatal; all fields have defaults.
- **`pkg/db`** — `VictoriaDB` wraps VictoriaMetrics (`/api/v1/import/prometheus`, `/api/v1/query`) and VictoriaLogs (`/insert/jsonline`, `/select/logsql/query`). Metrics use Prometheus text format; logs use NDJSON. The query step is hardcoded to `4200` (70 min) to bridge the gap between 5-minute regular collection and the ~1-hour SRUM rows.
- **`pkg/collector`** — Platform-specific via Go build tags (`//go:build darwin` / `//go:build windows`). Implements `CollectLogs`, `CollectMetrics`, `CollectProcessMetrics`, and `CollectSrumHistoricalMetrics`. On macOS, logs come from `log show --style ndjson`, streamed line by line and sent to VictoriaLogs in batches of `logBatchSize` (`pkg/collector/logshow.go`) so memory stays flat when logs are busy; don't read the whole output into memory. On Windows, SRUM data is read from `C:\Windows\System32\sru\SRUDB.dat` by creating a VSS shadow copy (to bypass the DiagTrack lock), then parsing the ESE database format.
- **`pkg/llm`** — `Provider` interface with three methods: `GenerateSQL`, `ExplainResults`, `GenerateRecommendations`.
- **`pkg/gemini`** / **`pkg/claude`** / **`pkg/ollama`** / **`pkg/llamacpp`** — Implement `llm.Provider`. Gemini uses `gemini-3-flash-preview`. Claude uses the official Anthropic Go SDK (`anthropic-sdk-go/v2`) and defaults to `claude-sonnet-5-5`. The prompt engineering in `gemini/client.go` is critical — LLM rules define valid metric names, label conventions, and query syntax.
- **`pkg/rl`** — SQLite (`zenith_rl.db`) experience replay store. Every query/recommendation logs prompt, generated query, and result. Users can later submit feedback tied to an interaction ID.

### Platform-Specific Details

- **macOS**: Process metrics filter to RSS > 50 MB to reduce noise.
- **Windows**: SRUM collection uses `internal/go-ese-patched` (a local fork of `www.velocidex.com/golang/go-ese` via `go.mod` replace directive) to parse the ESE database format. The `SruDbIdMapTable` maps integer IDs to app paths, service names and package names (IdType 0–2, UTF-16 strings) and user SIDs (IdType 3, binary). Platform-independent SRUM decoding lives in `pkg/collector/srum.go` (tested on any OS). SRUM rows are written with their own timestamps and the label `source="srum"` via `VictoriaDB.InsertMetricSamples` (batched); each row is about one hour of usage, so queries need `sum_over_time`. The newest ingested row time is kept in `zenith_srum_state.json`. SRUDB.dat is read every `collect_interval` (`runSRUMCollection`, never two at once); the state file also keeps `last_read`/`last_file_mod_time` so `srumDbNeedsRead` skips the VSS copy while the file is unchanged, with a full read at least hourly. Windows still only adds rows at its ~hourly flush. Pending SRUM data is not decoded from the registry (current Windows keeps it in memory and the old `SRUM\Extensions\{GUID}\RecordSets` cache has no public format, see `docs/srum-registry.md`); `ProbeSrumRegistry` (`srum_probe_windows.go`) only logs any RecordSets value names, types and sizes it finds. Live per-process disk I/O (`collectProcessIOMetrics`) is collected every 5 minutes via `GetProcessIoCounters`.

### Configuration

All settings live in `config.json` (see `config.json.example`). Key fields:

- `listen_address`: Interface for `zenith-server` and the VictoriaMetrics/VictoriaLogs processes it starts (`-listen` flag). The default `127.0.0.1` is local-only. When it's a loopback address, `pkg/localonly.Guard` also rejects non-loopback clients and non-local `Host` headers (DNS rebinding). `0.0.0.0` exposes everything to the network without authentication.
- `llm_provider`: `"gemini"`, `"claude"`, `"ollama"`, `"llamacpp"`, or `"none"` (default). With `none`, no LLM is set up and `requireLLM` makes `/query` and `/recommend` return 503; collection, `/data` and the Claude Code skill don't need an LLM.
- `claude_api_key` / `claude_model` / `claude_base_url` / `claude_refusal_fallback`: Claude provider settings. `ANTHROPIC_API_KEY` env var (or `-claude-key` flag) takes precedence over `claude_api_key`. `claude_base_url` optionally points at a gateway; set `claude_refusal_fallback` to `false` if that endpoint rejects beta features.
- `metrics_bin` / `logs_bin`: Paths to VictoriaMetrics and VictoriaLogs binaries
- `collect_interval`: Duration string (e.g. `"5m"`)
- `disk_scan_interval` (`"6h"`, or `"off"`) / `disk_scan_paths` (default: home) / `disk_scan_depth` / `disk_scan_top` / `disk_scan_min_file_mb`: Folder size scan (`pkg/collector/folderscan.go`). It runs on its own goroutine (`startDiskScanner`), saves `zenith_disk_scan.json` (served at `/data/disk/scan`) and writes `folder_size_bytes`, `large_file_bytes`, `cleanup_candidate_bytes` and `disk_scan_*` samples stamped at scan time. Cleanup categories live in `cleanupByName` / `cleanupByHomePath`. Volume usage (`disk_*_bytes`, `pkg/collector/disk.go`) is collected every `collect_interval`.
- `gemini_api_key`: Can also be set via `GEMINI_API_KEY` env var (takes precedence)
