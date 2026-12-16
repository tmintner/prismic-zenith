package dataapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stethos/pkg/db"
	"stethos/pkg/live"
)

var fixedNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

type fakes struct {
	logQuery  live.LogQuery
	procOpts  live.ProcOptions
	sample    time.Duration
	logsCalls int
}

func newTestServer(t *testing.T) (*httptest.Server, *fakes, *db.Store) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	store.InsertMetricSamples([]db.MetricSample{
		{Name: "cpu_usage_pct", Value: 40, Labels: map[string]string{"host": "localhost"}, Time: fixedNow.Add(-time.Hour)},
		{Name: "cpu_usage_pct", Value: 60, Labels: map[string]string{"host": "localhost"}, Time: fixedNow},
	})

	f := &fakes{}
	lv := Live{
		System: func(ctx context.Context, sample time.Duration) (*live.System, error) {
			f.sample = sample
			return &live.System{OS: "test", CPU: live.CPUInfo{UsagePct: 12}}, nil
		},
		Processes: func(ctx context.Context, opts live.ProcOptions) (*live.ProcList, error) {
			f.procOpts = opts
			return &live.ProcList{Sort: opts.Sort, Processes: []live.Proc{{PID: 1, Name: "kernel_task", CPUPct: 5}}}, nil
		},
		Logs: func(ctx context.Context, q live.LogQuery) (*live.LogResult, error) {
			f.logQuery = q
			f.logsCalls++
			return &live.LogResult{Matched: 1, Entries: []live.LogEntry{{Process: "kernel", Message: "boom"}}}, nil
		},
	}
	mux := http.NewServeMux()
	lv.fill()
	h := &handler{hist: store, live: lv, now: func() time.Time { return fixedNow }}
	mux.HandleFunc("/data/schema", h.handle(h.schema, http.MethodGet))
	mux.HandleFunc("/data/live/system", h.handle(h.liveSystem, http.MethodGet))
	mux.HandleFunc("/data/live/processes", h.handle(h.liveProcesses, http.MethodGet))
	mux.HandleFunc("/data/live/logs", h.handle(h.liveLogs, http.MethodGet))
	mux.HandleFunc("/data/history/sql", h.handle(h.historySQL, http.MethodGet, http.MethodPost))
	mux.HandleFunc("/data/history/names", h.handle(h.historyNames, http.MethodGet))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, f, store
}

func get(t *testing.T, srv *httptest.Server, path string, params url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path + "?" + params.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestLiveLogsParams(t *testing.T) {
	srv, f, _ := newTestServer(t)
	resp, body := get(t, srv, "/data/live/logs", url.Values{"level": {"ERROR"}, "process": {"kernel"}, "last": {"2h"}, "limit": {"99999"}, "stats": {"process"}})
	if resp.StatusCode != 200 || !strings.Contains(body, "boom") {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	q := f.logQuery
	if q.Level != "error" || q.Process != "kernel" || q.StatsBy != "process" || q.Limit != maxLogLimit {
		t.Errorf("query %+v", q)
	}
	if !q.End.Equal(fixedNow) || !q.Start.Equal(fixedNow.Add(-2*time.Hour)) {
		t.Errorf("window %s - %s", q.Start, q.End)
	}

	// Defaults: last 15 minutes, 100 entries, 60s timeout.
	get(t, srv, "/data/live/logs", nil)
	if q := f.logQuery; !q.Start.Equal(fixedNow.Add(-15*time.Minute)) || q.Limit != 100 || q.Timeout != time.Minute {
		t.Errorf("defaults %+v", q)
	}

	// Absolute start/end and day units.
	get(t, srv, "/data/live/logs", url.Values{"start": {"1d"}, "end": {"2026-11-28T11:00:00Z"}})
	if q := f.logQuery; !q.Start.Equal(fixedNow.Add(-24*time.Hour)) || !q.End.Equal(time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("absolute window %s - %s", q.Start, q.End)
	}

	calls := f.logsCalls
	for _, bad := range []url.Values{
		{"level": {"loud"}},
		{"stats": {"pid"}},
		{"last": {"8d"}},
		{"last": {"soon"}},
		{"start": {"2h"}, "last": {"1h"}},
		{"start": {"1h"}, "end": {"2h"}},
		{"limit": {"-1"}},
	} {
		if resp, body := get(t, srv, "/data/live/logs", bad); resp.StatusCode != 400 {
			t.Errorf("%v: status %d %s, want 400", bad, resp.StatusCode, body)
		}
	}
	if f.logsCalls != calls {
		t.Error("an invalid request reached the log reader")
	}
}

func TestLiveProcessesAndSystem(t *testing.T) {
	srv, f, _ := newTestServer(t)
	resp, body := get(t, srv, "/data/live/processes", url.Values{"sort": {"memory"}, "by": {"name"}, "limit": {"3"}, "sample": {"30s"}})
	if resp.StatusCode != 200 || !strings.Contains(body, "kernel_task") {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	if o := f.procOpts; o.Sort != "memory" || !o.ByName || o.Limit != 3 || o.Sample != maxSample {
		t.Errorf("opts %+v", o)
	}
	if resp, _ := get(t, srv, "/data/live/processes", url.Values{"sort": {"io"}}); resp.StatusCode != 400 {
		t.Errorf("sort=io status %d", resp.StatusCode)
	}
	resp, body = get(t, srv, "/data/live/system", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `"usage_pct":12`) || f.sample != time.Second {
		t.Errorf("system %d %s sample %s", resp.StatusCode, body, f.sample)
	}
}

func TestHistorySQL(t *testing.T) {
	srv, _, _ := newTestServer(t)
	resp, body := get(t, srv, "/data/history/sql", url.Values{"q": {"SELECT name, AVG(value) AS avg FROM metrics WHERE name = 'cpu_usage_pct' GROUP BY name"}})
	if resp.StatusCode != 200 {
		t.Fatalf("status %d %s", resp.StatusCode, body)
	}
	var res db.QueryResult
	json.Unmarshal([]byte(body), &res)
	if len(res.Rows) != 1 || res.Rows[0][1] != 50.0 || res.Columns[1] != "avg" {
		t.Errorf("result %s", body)
	}

	// POST body.
	r, err := http.Post(srv.URL+"/data/history/sql?limit=1", "text/plain", strings.NewReader("SELECT value FROM metrics ORDER BY ts"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(b), `"truncated":true`) {
		t.Errorf("POST: %d %s", r.StatusCode, b)
	}

	for _, q := range []string{"", "DELETE FROM samples", "SELECT nope FROM metrics"} {
		if resp, body := get(t, srv, "/data/history/sql", url.Values{"q": {q}}); resp.StatusCode != 400 {
			t.Errorf("%q: status %d %s, want 400", q, resp.StatusCode, body)
		}
	}

	resp, body = get(t, srv, "/data/history/names", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `"name":"cpu_usage_pct","series":1,"samples":2`) {
		t.Errorf("names %d %s", resp.StatusCode, body)
	}
}

func TestMethodAndSchema(t *testing.T) {
	srv, _, _ := newTestServer(t)
	r, err := http.Post(srv.URL+"/data/live/logs", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /data/live/logs: %d", r.StatusCode)
	}
	resp, body := get(t, srv, "/data/schema", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "/data/history/sql") || !strings.Contains(body, "process_cpu_pct") {
		t.Errorf("schema %d", resp.StatusCode)
	}
}

func TestParseTime(t *testing.T) {
	h := &handler{now: func() time.Time { return fixedNow }}
	cases := map[string]time.Time{
		"now":                  fixedNow,
		"2h":                   fixedNow.Add(-2 * time.Hour),
		"-30m":                 fixedNow.Add(-30 * time.Minute),
		"1d12h":                fixedNow.Add(-36 * time.Hour),
		"1700000000":           time.Unix(1700000000, 0),
		"2026-11-28T10:00:00Z": time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
		"2026-11-28 10:00":     time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local),
	}
	for in, want := range cases {
		got, err := h.parseTime(in)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseTime(%q) = %s, %v; want %s", in, got, err, want)
		}
	}
	if _, err := h.parseTime("yesterday"); err == nil {
		t.Error("parseTime(yesterday) accepted")
	}
}

func TestDiskScan(t *testing.T) {
	mux := http.NewServeMux()
	path := filepath.Join(t.TempDir(), "scan.json")
	RegisterDiskScan(mux, path)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if resp, _ := get(t, srv, "/data/disk/scan", nil); resp.StatusCode != 404 {
		t.Errorf("before scan: %d", resp.StatusCode)
	}
	os.WriteFile(path, []byte(`{"roots":[]}`), 0o600)
	if resp, body := get(t, srv, "/data/disk/scan", nil); resp.StatusCode != 200 || body != `{"roots":[]}` {
		t.Errorf("after scan: %d %s", resp.StatusCode, body)
	}
}
