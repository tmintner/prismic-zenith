# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Build Commands

```bash
# Build stethos for macOS (output to bin/)
make build-mac

# Build for Windows (cross-compile)
make build-windows

# Clean binaries
make clean
```

The server is pure Go (`modernc.org/sqlite`, macOS logs via `log show`, gopsutil via purego), and the Makefile builds it with `CGO_ENABLED=0`, so it needs no C toolchain. Keep it free of cgo dependencies. Tests run without cgo too: `CGO_ENABLED=0 go test ./...`; check the Windows build with `GOOS=windows CGO_ENABLED=0 go vet ./...`. Never compile an API key into a binary: provider keys come only from `config.json` or environment variables at runtime.

## Running Tests

```bash
# Run all tests
go test ./...

# Run tests in a specific package
go test ./pkg/db/...

# Run a single test
go test ./pkg/db/ -run TestInsertAndQuery

# Skip the tests that read the real OS (log show, processes)
go test -short ./...
```

Store tests use a temporary SQLite file; `pkg/dataapi` and `cmd/stethos` tests swap in fake live readers.

## Running the System

1. Optionally copy `config.json.example` to `config.json` (all fields have defaults).
2. Start the server (no other processes needed; it only starts `llama-server` for the `llamacpp` provider):
   ```bash
   ./bin/stethos
   ```
3. Query it with the Claude Code skill (`plugin/skills/stethos/scripts/stethos.sh now`), or, with an LLM provider, `curl localhost:8080/query -d '{"query": "..."}'`.

## Architecture

### Live first, small history

`cmd/stethos` is the only binary. Questions about now are answered live from the OS (`pkg/live`). Logs are never stored: the OS keeps them (macOS unified log, Windows Event Log), and `pkg/live` searches them per request. A scheduler records, every `collect_interval`, only what the OS throws away (CPU, memory, swap, per-process CPU/memory, network counters, volume usage, SRUM on Windows) plus the folder scan, into SQLite (`pkg/db`, `stethos_history.db`). An hourly pruner deletes samples older than `history_retention`. There is no CLI; `/query`, `/recommend` and `/feedback` are plain HTTP.

### HTTP API (stethos)

| Endpoint | Method | Description |
|---|---|---|
| `/query` | POST | Natural language → LLM → `LIVE:`/`LOG:`/`SQL:` request → results → explanation |
| `/recommend` | GET/POST | Proactive system health recommendations |
| `/feedback` | POST | Submit `good`/`bad` feedback on an interaction ID |
| `/health` | any | Liveness check, no LLM/DB call |
| `/data/...` | GET | Read-only data API (`pkg/dataapi`), no LLM: `/data/live/{system,processes,logs}`, `/data/history/{sql,names}` (read-only SQL; `sql` also takes POST), `/data/schema`, `/data/disk/scan`. |

### Claude Code Skill

`plugin/` is a Claude Code plugin (manifest in `plugin/.claude-plugin/plugin.json`, its own `README.md` and `LICENSE`) holding the skill in `plugin/skills/stethos/`; `.claude/skills/stethos` is a symlink to it, so edit the files under `plugin/`. Keep everything the plugin uses inside `plugin/`, raise `version` in `plugin.json` with each plugin release, and run `claude plugin validate ./plugin` after changing it. The skill lets Claude Code investigate the machine using the `/data` API. Claude picks live data, log searches or SQL and does the analysis itself, so the server's LLM isn't used. `SKILL.md` tells Claude to answer questions about now from live data and to use history only for questions about the past; `scripts/stethos.sh` wraps the endpoints with curl (`health`, `now`, `system`, `processes`, `logs key=value...`, `disk`, `history`, `names`, `schema`) and honors `STETHOS_SERVER` / `STETHOS_TIMEOUT`. `pkg/dataapi/schema.go` describes the endpoints and what the collectors record. Keep it, `SKILL.md`, the prompt in `pkg/llm/prompt.go` and the `now` command in sync when metrics or endpoints change.

History SQL (`db.Store.Query`) runs on a separate `mode=ro` + `query_only` connection, and `CheckReadQuery` accepts only one `SELECT`/`WITH` statement. The `metrics` view joins `series` (name + canonical JSON labels) and `samples` (unix-second `ts`, `INSERT OR REPLACE` per series and second) and exposes common labels as columns; add a column there when a new label matters for queries.

Live logs (`pkg/live`): on macOS `QueryLogs` runs `/usr/bin/log show --style ndjson --start --end --predicate` (filters become an NSPredicate in `BuildPredicate`), streams the output line by line into a ring buffer of the newest `limit` entries or a per-key counter for `stats`, and kills `log show` at `timeout`, returning the partial result with a note. Don't read the whole `log show` output into memory; it can be hundreds of MB. On Windows it uses `EvtQuery` with an XPath time/level/provider filter in reverse order and renders messages with `EvtFormatMessage`. Entries are returned newest first on both.

### LLM Query Flow

All providers share one prompt and output cleaner in `pkg/llm/prompt.go` (`QueryPrompt`, `CleanQuery`); the prompt there is critical, since it defines the request formats, metric names and SQL conventions. The LLM (`pkg/gemini`, `pkg/claude`, `pkg/ollama`, or `pkg/llamacpp`) turns a question into one line: `LIVE:system` / `LIVE:processes cpu|memory`, `LOG:key=value ...` (parsed by `llm.ParseKV` into a live log query), or `SQL:SELECT ...` over the history. `executeRequest` in `cmd/stethos/requests.go` runs it. Failed requests are retried up to 3 times. `/recommend` sends live state, top apps, the last hour's error counts and 24 hours of history (`recommendationData`). All interactions are logged to `stethos_rl.db` (SQLite) for feedback tracking.

### Key Packages

- **`pkg/config`** — Loads `config.json` with OS-aware defaults. Missing file is non-fatal; all fields have defaults. `ParseDuration` accepts a `d` unit.
- **`pkg/db`** — `Store`: the SQLite history (`InsertMetric`, `InsertMetricSamples` in one transaction, `Prune`, read-only `Query`/`QueryText`, `Names`).
- **`pkg/live`** — Reads the OS now: `Snapshot` (system), `Processes` (CPU sampled with `CPUTracker` over ~1 s), `Volumes`, `QueryLogs` (`logs_darwin.go`, `logs_windows.go`).
- **`pkg/collector`** — `CollectMetrics` records the interval metrics (shared code in `collector.go`; platform extras in `platformCollectors`, build tags `//go:build darwin` / `//go:build windows`). `process_cpu_pct` is the average since the previous collection (a package-level `live.CPUTracker`), so it starts with the second collection. `CollectSrumHistoricalMetrics` on Windows reads `C:\Windows\System32\sru\SRUDB.dat` by creating a VSS shadow copy (to bypass the DiagTrack lock), then parsing the ESE database format.
- **`pkg/llm`** — `Provider` interface with three methods: `GenerateSQL`, `ExplainResults`, `GenerateRecommendations`, plus the shared query prompt.
- **`pkg/gemini`** / **`pkg/claude`** / **`pkg/ollama`** / **`pkg/llamacpp`** — Implement `llm.Provider`. Gemini uses `gemini-3-flash-preview`. Claude uses the official Anthropic Go SDK (`anthropic-sdk-go/v2`) and defaults to `claude-sonnet-5-5`.
- **`pkg/rl`** — SQLite (`stethos_rl.db`) experience replay store. Every query/recommendation logs prompt, generated request, and result. Users can later submit feedback tied to an interaction ID.

### Platform-Specific Details

- **Both**: Process samples are recorded for processes with RSS >= 50 MB or CPU >= 1%. Without admin rights, processes of other users (root daemons) can't be read; live lists count them as `unreadable`.
- **Windows**: SRUM collection uses `internal/go-ese-patched` (a local fork of `www.velocidex.com/golang/go-ese` via `go.mod` replace directive) to parse the ESE database format. The `SruDbIdMapTable` maps integer IDs to app paths, service names and package names (IdType 0–2, UTF-16 strings) and user SIDs (IdType 3, binary). Platform-independent SRUM decoding lives in `pkg/collector/srum.go` (tested on any OS). SRUM rows are written with their own timestamps and the label `source="srum"` via `Store.InsertMetricSamples`; each row is about one hour of usage, so queries `SUM` them. The newest ingested row time is kept in `stethos_srum_state.json`. SRUDB.dat is read every `collect_interval` (`runSRUMCollection`, never two at once); the state file also keeps `last_read`/`last_file_mod_time` so `srumDbNeedsRead` skips the VSS copy while the file is unchanged, with a full read at least hourly. Windows still only adds rows at its ~hourly flush. Pending SRUM data is not decoded from the registry (current Windows keeps it in memory and the old `SRUM\Extensions\{GUID}\RecordSets` cache has no public format, see `docs/srum-registry.md`); `ProbeSrumRegistry` (`srum_probe_windows.go`) only logs any RecordSets value names, types and sizes it finds. Live per-process disk I/O (`collectProcessIOMetrics`) is collected every 5 minutes via `GetProcessIoCounters`.

### Configuration

All settings live in `config.json` (see `config.json.example`). Key fields:

- `listen_address`: Interface `stethos` listens on (`-listen` flag). The default `127.0.0.1` is local-only. When it's a loopback address, `pkg/localonly.Guard` also rejects non-loopback clients and non-local `Host` headers (DNS rebinding). `0.0.0.0` exposes everything to the network without authentication.
- `llm_provider`: `"gemini"`, `"claude"`, `"ollama"`, `"llamacpp"`, or `"none"` (default). With `none`, no LLM is set up and `requireLLM` makes `/query` and `/recommend` return 503; collection, `/data` and the Claude Code skill don't need an LLM.
- `claude_api_key` / `claude_model` / `claude_base_url` / `claude_refusal_fallback`: Claude provider settings. `ANTHROPIC_API_KEY` env var (or `-claude-key` flag) takes precedence over `claude_api_key`. `claude_base_url` optionally points at a gateway; set `claude_refusal_fallback` to `false` if that endpoint rejects beta features.
- `collect_interval`: Duration string (e.g. `"5m"`)
- `history_db` (`"stethos_history.db"`, `-history-db`) / `history_retention` (`"30d"`, `-retention`): the SQLite history and how long samples are kept. Old `metrics_*`/`logs_*` keys in `config.json` are ignored. The project was called Zenith before: at startup `migrateLegacyFiles` (`cmd/stethos/migrate.go`) renames `zenith_*` data files in the working directory to `stethos_*` without overwriting anything, a `history_db` of `zenith_history.db` is read as `stethos_history.db`, and `stethos.sh` still honors `ZENITH_SERVER`/`ZENITH_TIMEOUT`.
- `disk_scan_interval` (`"6h"`, or `"off"`) / `disk_scan_paths` (default: home) / `disk_scan_depth` / `disk_scan_top` / `disk_scan_min_file_mb`: Folder size scan (`pkg/collector/folderscan.go`). It runs on its own goroutine (`startDiskScanner`), saves `stethos_disk_scan.json` (served at `/data/disk/scan`) and writes `folder_size_bytes`, `large_file_bytes`, `cleanup_candidate_bytes` and `disk_scan_*` samples stamped at scan time. Cleanup categories live in `cleanupByName` / `cleanupByHomePath`. Volume usage (`disk_*_bytes`, via `live.Volumes`) is collected every `collect_interval`.
- `gemini_api_key`: Can also be set via `GEMINI_API_KEY` env var (takes precedence)
