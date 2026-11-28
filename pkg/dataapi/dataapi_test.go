package dataapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"zenith/pkg/db"
)

// newTestServer wires the data API to a fake VictoriaMetrics/VictoriaLogs
// backend that records the last request it received.
func newTestServer(t *testing.T) (*httptest.Server, *http.Request) {
	t.Helper()
	last := &http.Request{}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*last = *r
		switch r.URL.Path {
		case "/select/logsql/query":
			w.Header().Set("Content-Type", "application/stream+json")
			io.WriteString(w, `{"_msg":"boom","processName":"kernel"}`+"\n")
		case "/api/v1/query":
			if r.URL.Query().Get("query") == "bad(" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"status":"error","error":"syntax error"}`)
				return
			}
			fallthrough
		default:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}
	}))
	t.Cleanup(backend.Close)

	mux := http.NewServeMux()
	h := &handler{src: db.NewVictoriaDB(backend.URL, backend.URL), now: func() time.Time {
		return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	}}
	mux.HandleFunc("/data/schema", h.get(h.schema))
	mux.HandleFunc("/data/metrics/query", h.get(h.metricsQuery))
	mux.HandleFunc("/data/metrics/query_range", h.get(h.metricsQueryRange))
	mux.HandleFunc("/data/metrics/label_values", h.get(h.labelValues))
	mux.HandleFunc("/data/logs/query", h.get(h.logsQuery))
	mux.HandleFunc("/data/logs/field_values", h.get(h.logFieldValues))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, last
}

func get(t *testing.T, srv *httptest.Server, path string, params url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path + "?" + params.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestMetricsQueryDefaultsStepAndPassesThrough(t *testing.T) {
	srv, last := newTestServer(t)
	resp, body := get(t, srv, "/data/metrics/query", url.Values{"query": {"avg(cpu_usage_pct)"}, "extra": {"dropped"}})
	if resp.StatusCode != 200 || body == "" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	q := last.URL.Query()
	if last.URL.Path != "/api/v1/query" || q.Get("query") != "avg(cpu_usage_pct)" || q.Get("step") != "4200" {
		t.Errorf("unexpected backend request %s?%s", last.URL.Path, last.URL.RawQuery)
	}
	if q.Has("extra") {
		t.Errorf("unknown parameter forwarded: %s", last.URL.RawQuery)
	}
}

func TestMetricsQueryRelaysBackendError(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, body := get(t, srv, "/data/metrics/query", url.Values{"query": {"bad("}})
	if resp.StatusCode != http.StatusUnprocessableEntity || body != `{"status":"error","error":"syntax error"}` {
		t.Errorf("status %d body %q", resp.StatusCode, body)
	}
}

func TestMissingQueryIsBadRequest(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, p := range []string{"/data/metrics/query", "/data/metrics/query_range", "/data/logs/query", "/data/logs/field_values"} {
		if resp, _ := get(t, srv, p, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", p, resp.StatusCode)
		}
	}
}

func TestRangeQueryDefaults(t *testing.T) {
	srv, last := newTestServer(t)
	get(t, srv, "/data/metrics/query_range", url.Values{"query": {"cpu_usage_pct"}})
	q := last.URL.Query()
	if last.URL.Path != "/api/v1/query_range" || q.Get("start") != "2026-11-28T11:00:00Z" || q.Get("step") != "5m" {
		t.Errorf("unexpected backend request %s?%s", last.URL.Path, last.URL.RawQuery)
	}
}

func TestRelativeTimes(t *testing.T) {
	srv, last := newTestServer(t)
	get(t, srv, "/data/metrics/query_range", url.Values{"query": {"x"}, "start": {"-6h"}, "end": {"now"}})
	q := last.URL.Query()
	if q.Get("start") != "2026-11-28T06:00:00Z" || q.Get("end") != "2026-11-28T12:00:00Z" {
		t.Errorf("relative times not resolved: %s", last.URL.RawQuery)
	}
	get(t, srv, "/data/logs/query", url.Values{"query": {"*"}, "start": {"1700000000"}})
	if got := last.URL.Query().Get("start"); got != "1700000000" {
		t.Errorf("absolute start changed to %q", got)
	}
}

func TestLabelValuesValidatesLabel(t *testing.T) {
	srv, last := newTestServer(t)
	if resp, _ := get(t, srv, "/data/metrics/label_values", url.Values{"label": {"../admin"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d, want 400", resp.StatusCode)
	}
	get(t, srv, "/data/metrics/label_values", url.Values{"label": {"process_name"}, "match": {"process_cpu_pct"}})
	if last.URL.Path != "/api/v1/label/process_name/values" || last.URL.Query().Get("match[]") != "process_cpu_pct" {
		t.Errorf("unexpected backend request %s?%s", last.URL.Path, last.URL.RawQuery)
	}
}

func TestLogsQueryDefaults(t *testing.T) {
	srv, last := newTestServer(t)
	resp, body := get(t, srv, "/data/logs/query", url.Values{"query": {"messageType:i(error)"}})
	if resp.StatusCode != 200 || body != `{"_msg":"boom","processName":"kernel"}`+"\n" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	q := last.URL.Query()
	if q.Get("start") != "2026-11-27T12:00:00Z" || q.Get("limit") != "200" {
		t.Errorf("unexpected defaults: %s", last.URL.RawQuery)
	}

	// An explicit _time filter disables the default window; limit is capped.
	get(t, srv, "/data/logs/query", url.Values{"query": {"_time:7d error"}, "limit": {"999999"}})
	q = last.URL.Query()
	if q.Has("start") || q.Get("limit") != "5000" {
		t.Errorf("unexpected params: %s", last.URL.RawQuery)
	}

	if resp, _ := get(t, srv, "/data/logs/query", url.Values{"query": {"*"}, "limit": {"-1"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("negative limit: status %d, want 400", resp.StatusCode)
	}
}

func TestLogFieldValuesDefaultsQuery(t *testing.T) {
	srv, last := newTestServer(t)
	get(t, srv, "/data/logs/field_values", url.Values{"field": {"processName"}})
	q := last.URL.Query()
	if last.URL.Path != "/select/logsql/field_values" || q.Get("field") != "processName" || q.Get("query") != "*" {
		t.Errorf("unexpected backend request %s?%s", last.URL.Path, last.URL.RawQuery)
	}
}

func TestSchemaAndMethod(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, body := get(t, srv, "/data/schema", nil)
	var s SchemaInfo
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &s) != nil || len(s.Metrics) == 0 {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	post, err := http.Post(srv.URL+"/data/metrics/query", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	post.Body.Close()
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d, want 405", post.StatusCode)
	}
}

func TestBackendDownIsBadGateway(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, db.NewVictoriaDB("http://127.0.0.1:1", "http://127.0.0.1:1"))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if resp, _ := get(t, srv, "/data/metrics/names", nil); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d, want 502", resp.StatusCode)
	}
}

func TestDiskScanEndpoint(t *testing.T) {
	path := t.TempDir() + "/scan.json"
	mux := http.NewServeMux()
	RegisterDiskScan(mux, path)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if resp, body := get(t, srv, "/data/disk/scan", nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "no folder scan yet") {
		t.Errorf("before scan: status %d body %q", resp.StatusCode, body)
	}
	if err := os.WriteFile(path, []byte(`{"roots":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if resp, body := get(t, srv, "/data/disk/scan", nil); resp.StatusCode != 200 || body != `{"roots":[]}` {
		t.Errorf("after scan: status %d body %q", resp.StatusCode, body)
	}
}
