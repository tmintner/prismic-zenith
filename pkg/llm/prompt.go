package llm

import (
	"fmt"
	"regexp"
	"strings"
)

// Request prefixes returned by GenerateSQL (after CleanQuery).
const (
	PrefixLive = "LIVE:" // LIVE:system, LIVE:processes cpu|memory
	PrefixLog  = "LOG:"  // LOG:key=value ... (live OS log search)
	PrefixSQL  = "SQL:"  // SQL:SELECT ... over the history database
)

// SystemPrompt is the shared system instruction for query generation.
const SystemPrompt = "You are Stethos, an AI agent that analyzes this computer's performance and health. " +
	"You answer with exactly one data request on one line. Be extremely concise and avoid conversational filler."

// QueryInstructions explains the request formats. Providers send it with the
// user's question (QueryPrompt), or as their system prompt.
const QueryInstructions = `Choose EXACTLY ONE data request for the user's question and return it on ONE line, starting with one of these prefixes:

LIVE:system                  CPU %, load, memory, swap, volumes and network RIGHT NOW.
LIVE:processes cpu           top processes by CPU RIGHT NOW (LIVE:processes memory for memory).
LOG:key=value ...            search the operating system's log, read live. Keys:
                               last=15m|2h|1d (time window, default 15m)
                               level=error|fault|warning|info|debug (error includes fault/critical)
                               process=NAME (exact process name; on Windows the event provider)
                               contains="text" (text in the message; quote values with spaces)
                               stats=process|subsystem|level (count matches per value instead of listing them)
                               limit=N
SQL:SELECT ...               read the RECORDED HISTORY (SQLite). Use it ONLY when the question is about the past:
                               today, last 24 hours, yesterday, this morning, since a date, trends, peaks, averages over time.

Prefer LIVE: for questions about the present ("what is using my CPU", "is memory full", "how much disk is free").
Use LOG: for errors, crashes, warnings and events, also for past ones (the OS keeps its own log history).

History database (SQL:):
- View metrics(name, ts, time, value, process_name, pid, app_name, user_name, source, interface, mountpoint, path, category).
  ts is unix seconds; time is local 'YYYY-MM-DD HH:MM:SS' text.
- Metric names (the name column):
  System-wide: cpu_usage_pct, memory_used_mb, memory_free_mb, swap_used_mb
  Per process (process_name, pid): process_cpu_pct (percent of one core), process_memory_mb
  Network counters since boot (interface): network_bytes_sent_total, network_bytes_received_total
  Volumes (mountpoint): disk_total_bytes, disk_used_bytes, disk_free_bytes, disk_used_pct
  Folder scan every 6h (path, category): folder_size_bytes, large_file_bytes, cleanup_candidate_bytes
  Windows SRUM, one row per ~hour of usage (app_name, user_name, source = 'srum'): srum_app_cycle_time_total,
    srum_app_foreground_cycle_time_total, srum_app_background_cycle_time_total, srum_app_bytes_read_total, srum_app_bytes_written_total

Rules:
1. Return ONLY ONE line, no markdown, no explanation.
2. SQL: one SELECT statement, SQLite dialect. ALWAYS filter by name and time, e.g. name = 'process_cpu_pct' AND ts >= unixepoch('now', '-24 hours').
3. SQL: per-app results GROUP BY process_name (an app can have many pids); rank with ORDER BY ... DESC LIMIT 10.
4. SQL: SRUM rows need source = 'srum'; SUM them for totals.
5. NEVER use placeholder values like 'your_process_name'; leave the filter out instead.

Examples:
"What is using my CPU?" -> LIVE:processes cpu
"How much memory is free?" -> LIVE:system
"Any errors in the last hour?" -> LOG:last=1h level=error stats=process
"Show recent wifi errors" -> LOG:last=1h level=error contains="wifi" limit=20
"Average CPU today" -> SQL:SELECT AVG(value) AS avg_cpu, MAX(value) AS max_cpu FROM metrics WHERE name = 'cpu_usage_pct' AND ts >= unixepoch('now', 'localtime', 'start of day', 'utc')
"Which apps used the most memory in the last 24 hours?" -> SQL:SELECT process_name, MAX(value) AS peak_mb, AVG(value) AS avg_mb FROM metrics WHERE name = 'process_memory_mb' AND ts >= unixepoch('now', '-24 hours') GROUP BY process_name ORDER BY peak_mb DESC LIMIT 10
"Most disk writes per app (SRUM)" -> SQL:SELECT app_name, SUM(value) AS bytes FROM metrics WHERE name = 'srum_app_bytes_written_total' AND source = 'srum' AND ts >= unixepoch('now', '-7 days') GROUP BY app_name ORDER BY bytes DESC LIMIT 10`

// QueryPrompt is the full user prompt for GenerateSQL.
func QueryPrompt(userQuery string) string {
	return fmt.Sprintf("%s\n\nQuestion: %s\n\nRequest:", QueryInstructions, userQuery)
}

var (
	thinkRE = regexp.MustCompile(`(?s)<think>.*?</think>`)
	labelRE = regexp.MustCompile(`(?i)^(request|response|answer|query)\s*:\s*`)
)

// CleanQuery extracts one request from model output and normalizes its
// prefix to LIVE:, LOG: or SQL:. Output with no known prefix that looks like
// SQL becomes SQL:; anything else is returned with SQL: so the database
// reports the error.
func CleanQuery(s string) string {
	s = thinkRE.ReplaceAllString(s, "")
	lines := strings.Split(strings.TrimSpace(s), "\n")
	clean := func(l string) string {
		l = strings.TrimSpace(l)
		l = strings.TrimSpace(strings.TrimPrefix(l, "->"))
		l = strings.TrimSpace(strings.Trim(l, "`"))
		return strings.TrimSpace(strings.Trim(labelRE.ReplaceAllString(l, ""), "`"))
	}

	for i, raw := range lines {
		line := clean(raw)
		if strings.HasPrefix(line, "```") || line == "" {
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, PrefixLive):
			return PrefixLive + strings.ToLower(strings.Join(strings.Fields(line[len(PrefixLive):]), " "))
		case strings.HasPrefix(upper, PrefixLog):
			return PrefixLog + strings.TrimSpace(line[len(PrefixLog):])
		case strings.HasPrefix(upper, PrefixSQL), strings.HasPrefix(upper, "METRIC:"):
			body := line[strings.Index(line, ":")+1:]
			return PrefixSQL + joinSQL(body, lines[i+1:])
		case strings.HasPrefix(upper, "SELECT ") || strings.HasPrefix(upper, "WITH "):
			return PrefixSQL + joinSQL(line, lines[i+1:])
		}
	}
	for _, raw := range lines {
		if line := clean(raw); line != "" && !strings.HasPrefix(line, "```") {
			return PrefixSQL + line
		}
	}
	return PrefixSQL
}

// joinSQL joins a statement that the model spread over several lines, up to
// a blank line or code fence, and drops a trailing semicolon.
func joinSQL(first string, rest []string) string {
	parts := []string{strings.TrimSpace(first)}
	for _, l := range rest {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "```") {
			break
		}
		parts = append(parts, strings.Trim(l, "`"))
	}
	q := strings.TrimSpace(strings.Join(parts, " "))
	return strings.TrimSpace(strings.TrimSuffix(strings.Trim(q, "`"), ";"))
}

// ParseKV parses `key=value key2="quoted value"` into a map. Keys are
// lowercased.
func ParseKV(s string) map[string]string {
	out := map[string]string{}
	s = strings.TrimSpace(s)
	for len(s) > 0 {
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = strings.TrimLeft(s[eq+1:], " ")
		var val string
		if len(s) > 0 && (s[0] == '"' || s[0] == '\'') {
			q := s[0]
			end := strings.IndexByte(s[1:], q)
			if end < 0 {
				val, s = s[1:], ""
			} else {
				val, s = s[1:end+1], s[end+2:]
			}
		} else {
			sp := strings.IndexByte(s, ' ')
			if sp < 0 {
				val, s = s, ""
			} else {
				val, s = s[:sp], s[sp+1:]
			}
		}
		if i := strings.LastIndexByte(key, ' '); i >= 0 { // stray words before the key
			key = key[i+1:]
		}
		out[key] = val
		s = strings.TrimSpace(s)
	}
	return out
}
