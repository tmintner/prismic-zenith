package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"stethos/pkg/config"
	"stethos/pkg/db"
	"stethos/pkg/live"
	"stethos/pkg/llm"
)

// maxLLMRows bounds how many history rows are put into an LLM prompt.
const maxLLMRows = 200

// Hooks for tests.
var (
	liveSystem    = live.Snapshot
	liveProcesses = live.Processes
	liveLogs      = live.QueryLogs
)

// executeRequest runs one request produced by llm.CleanQuery: LIVE: reads the
// OS now, LOG: searches the OS log, SQL: queries the recorded history.
func executeRequest(ctx context.Context, store *db.Store, req string) (string, error) {
	switch {
	case strings.HasPrefix(req, llm.PrefixLive):
		return executeLive(ctx, strings.TrimPrefix(req, llm.PrefixLive))
	case strings.HasPrefix(req, llm.PrefixLog):
		q, err := logQueryFromKV(llm.ParseKV(strings.TrimPrefix(req, llm.PrefixLog)), time.Now())
		if err != nil {
			return "", err
		}
		res, err := liveLogs(ctx, q)
		if err != nil {
			return "", err
		}
		if res.Matched == 0 {
			return "", nil
		}
		return res.String(), nil
	default:
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return store.QueryText(ctx, strings.TrimPrefix(req, llm.PrefixSQL), maxLLMRows)
	}
}

func executeLive(ctx context.Context, what string) (string, error) {
	fields := strings.Fields(what)
	if len(fields) == 0 {
		fields = []string{"system"}
	}
	switch fields[0] {
	case "system":
		s, err := liveSystem(ctx, time.Second)
		if err != nil {
			return "", err
		}
		b, err := json.MarshalIndent(s, "", " ")
		return string(b), err
	case "processes":
		opts := live.ProcOptions{Sort: "cpu", Limit: 15, ByName: true}
		if len(fields) > 1 && fields[1] == "memory" {
			opts.Sort = "memory"
		}
		l, err := liveProcesses(ctx, opts)
		if err != nil {
			return "", err
		}
		return l.String(), nil
	}
	return "", fmt.Errorf("unknown LIVE request %q: use LIVE:system or LIVE:processes cpu|memory", what)
}

// logQueryFromKV builds a log query from LOG: key=value pairs.
func logQueryFromKV(kv map[string]string, now time.Time) (live.LogQuery, error) {
	q := live.LogQuery{
		End:       now,
		Level:     strings.ToLower(kv["level"]),
		Process:   kv["process"],
		Subsystem: kv["subsystem"],
		Contains:  kv["contains"],
		StatsBy:   strings.ToLower(kv["stats"]),
		Limit:     30,
		Timeout:   60 * time.Second,
	}
	last := 15 * time.Minute
	if s := kv["last"]; s != "" {
		d, err := config.ParseDuration(s)
		if err != nil || d <= 0 {
			return q, fmt.Errorf("invalid last=%q", s)
		}
		last = min(d, 7*24*time.Hour)
	}
	q.Start = now.Add(-last)
	if s := kv["limit"]; s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			q.Limit = min(n, 200)
		}
	}
	return q, q.Validate(now)
}

// recommendationData gathers live state, recent errors and the last day's
// history for GenerateRecommendations.
func recommendationData(ctx context.Context, store *db.Store) string {
	var b strings.Builder
	section := func(title, body string, err error) {
		fmt.Fprintf(&b, "== %s\n", title)
		if err != nil {
			fmt.Fprintf(&b, "(unavailable: %v)\n\n", err)
			return
		}
		if strings.TrimSpace(body) == "" {
			body = "(none)"
		}
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(body))
	}

	s, err := executeLive(ctx, "system")
	section("System now", s, err)
	s, err = executeLive(ctx, "processes cpu")
	section("Top apps by CPU now", s, err)
	s, err = executeLive(ctx, "processes memory")
	section("Top apps by memory now", s, err)

	now := time.Now()
	errs := live.LogQuery{Start: now.Add(-time.Hour), End: now, Level: "error", StatsBy: "process", Timeout: 60 * time.Second}
	if res, err := liveLogs(ctx, errs); err == nil {
		section("Error/fault log counts by process, last hour", res.String(), nil)
	} else {
		section("Error/fault log counts by process, last hour", "", err)
	}

	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s, err = store.QueryText(hctx, `SELECT name, ROUND(AVG(value), 1) AS avg, ROUND(MAX(value), 1) AS max
		FROM metrics WHERE name IN ('cpu_usage_pct', 'memory_used_mb', 'swap_used_mb') AND ts >= unixepoch('now', '-24 hours')
		GROUP BY name`, 10)
	section("Last 24 hours (recorded history)", s, err)
	s, err = store.QueryText(hctx, `SELECT process_name, ROUND(AVG(cpu), 1) AS avg_cpu_pct, ROUND(MAX(cpu), 1) AS peak_cpu_pct
		FROM (SELECT process_name, ts, SUM(value) AS cpu FROM metrics
			WHERE name = 'process_cpu_pct' AND ts >= unixepoch('now', '-24 hours') GROUP BY process_name, ts)
		GROUP BY process_name ORDER BY avg_cpu_pct DESC LIMIT 10`, 10)
	section("Top apps by average CPU, last 24 hours", s, err)
	return b.String()
}
