package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stethos/pkg/db"
	"stethos/pkg/live"
)

func TestExecuteRequest(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.InsertMetric("cpu_usage_pct", 42, nil)

	var gotLog live.LogQuery
	var gotProc live.ProcOptions
	liveLogs = func(ctx context.Context, q live.LogQuery) (*live.LogResult, error) {
		gotLog = q
		return &live.LogResult{Matched: 1, Entries: []live.LogEntry{{Process: "kernel", Level: "error", Message: "boom"}}}, nil
	}
	liveProcesses = func(ctx context.Context, o live.ProcOptions) (*live.ProcList, error) {
		gotProc = o
		return &live.ProcList{Sort: o.Sort, Processes: []live.Proc{{Name: "Safari", Count: 3, CPUPct: 50}}}, nil
	}
	liveSystem = func(ctx context.Context, d time.Duration) (*live.System, error) {
		return &live.System{OS: "test"}, nil
	}
	defer func() { liveLogs, liveProcesses, liveSystem = live.QueryLogs, live.Processes, live.Snapshot }()
	ctx := context.Background()

	out, err := executeRequest(ctx, store, "SQL:SELECT value FROM metrics WHERE name = 'cpu_usage_pct'")
	if err != nil || out != "value\n42\n" {
		t.Errorf("SQL: %q, %v", out, err)
	}
	if _, err := executeRequest(ctx, store, "SQL:DELETE FROM samples"); err == nil {
		t.Error("SQL DELETE accepted")
	}

	out, err = executeRequest(ctx, store, `LOG:last=2h level=error contains="link down" limit=5`)
	if err != nil || !strings.Contains(out, "boom") {
		t.Errorf("LOG: %q, %v", out, err)
	}
	if gotLog.Level != "error" || gotLog.Contains != "link down" || gotLog.Limit != 5 || gotLog.End.Sub(gotLog.Start) != 2*time.Hour {
		t.Errorf("log query %+v", gotLog)
	}
	if _, err := executeRequest(ctx, store, "LOG:level=loud"); err == nil {
		t.Error("bad level accepted")
	}

	out, err = executeRequest(ctx, store, "LIVE:processes memory")
	if err != nil || !strings.Contains(out, "Safari (x3)") || gotProc.Sort != "memory" || !gotProc.ByName {
		t.Errorf("LIVE processes: %q, %v, %+v", out, err, gotProc)
	}
	out, err = executeRequest(ctx, store, "LIVE:system")
	if err != nil || !strings.Contains(out, `"os": "test"`) {
		t.Errorf("LIVE system: %q, %v", out, err)
	}
	if _, err := executeRequest(ctx, store, "LIVE:weather"); err == nil {
		t.Error("unknown LIVE accepted")
	}

	data := recommendationData(ctx, store)
	for _, want := range []string{"System now", "Safari", "boom", "cpu_usage_pct\t42"} {
		if !strings.Contains(data, want) {
			t.Errorf("recommendation data lacks %q:\n%s", want, data)
		}
	}
}
