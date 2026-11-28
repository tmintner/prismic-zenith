package db

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVictoriaDB_InsertMetric(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/import/prometheus" {
			t.Errorf("Expected path /api/v1/import/prometheus, got %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.HasPrefix(string(body), `test_metric{host="localhost",test="true"} 42 `) {
			t.Errorf("unexpected body %q", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	v := NewVictoriaDB(server.URL, server.URL)
	labels := map[string]string{"test": "true", "host": "localhost"}
	err := v.InsertMetric("test_metric", 42.0, labels)
	if err != nil {
		t.Fatalf("Failed to insert metric: %v", err)
	}
}

func TestVictoriaDB_InsertLogs(t *testing.T) {
	var got []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/insert/jsonline" {
			t.Errorf("Expected path /insert/jsonline, got %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("_msg_field") != "eventMessage" || q.Get("_time_field") != "timestamp" {
			t.Errorf("missing _msg_field/_time_field params: %s", r.URL.RawQuery)
		}
		dec := json.NewDecoder(r.Body)
		for {
			var m map[string]any
			if err := dec.Decode(&m); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			got = append(got, m)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	v := NewVictoriaDB(server.URL, server.URL)
	entries := []LogEntry{
		// macOS `log show --style json` format.
		{Timestamp: "2026-11-28 14:11:50.158608-0600", ProcessName: "test-process", EventMessage: "batch message 1"},
		// Windows event log SystemTime (7 fractional digits).
		{Timestamp: "2026-11-28T20:11:51.1586080Z", ProcessName: "svc", EventMessage: "batch message 2"},
		// Unparseable: cleared so VictoriaLogs keeps the line with ingestion time.
		{Timestamp: "garbage", ProcessName: "x", EventMessage: "batch message 3"},
	}
	if err := v.InsertLogs(entries); err != nil {
		t.Fatalf("Failed to insert logs: %v", err)
	}
	want := []string{"2026-11-28T20:11:50.158608Z", "2026-11-28T20:11:51.158608Z", ""}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i]["timestamp"] != w {
			t.Errorf("line %d: timestamp %v, want %q", i, got[i]["timestamp"], w)
		}
		if got[i]["eventMessage"] != entries[i].EventMessage {
			t.Errorf("line %d: eventMessage %v", i, got[i]["eventMessage"])
		}
	}
}

func TestVictoriaDB_InsertLog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/insert/jsonline" || r.URL.Query().Get("_msg_field") != "eventMessage" || r.URL.Query().Get("_time_field") != "timestamp" {
			t.Errorf("unexpected request %s", r.URL)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"timestamp":"2026-11-28T20:11:51.1234567Z"`) {
			t.Errorf("unexpected body %s", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	err := NewVictoriaDB(server.URL, server.URL).InsertLog(LogEntry{Timestamp: "2026-11-28T20:11:51.1234567Z", EventMessage: "m"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestVictoriaDB_QueryLogs(t *testing.T) {
	mockResponse := `{"processName":"wifid","_msg":"connected"}` + "\n"

	tests := []struct {
		name      string
		query     string
		wantQuery string
		wantStart bool
	}{
		{"filter", `processName:"wifid"`, `processName:"wifid"`, true},
		{"pipes and OR", `* | filter _msg:i(error) OR messageType:i(error) | limit 10`, `* | filter _msg:i(error) OR messageType:i(error) | limit 10`, true},
		{"empty", "", "*", true},
		{"own time filter", `_time:7d processName:"wifid"`, `_time:7d processName:"wifid"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := time.Now().Add(-24*time.Hour - time.Second)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/select/logsql/query" {
					t.Errorf("Expected path /select/logsql/query, got %s", r.URL.Path)
				}
				q := r.URL.Query()
				if q.Get("query") != tt.wantQuery {
					t.Errorf("query = %q, want %q", q.Get("query"), tt.wantQuery)
				}
				start := q.Get("start")
				if !tt.wantStart {
					if start != "" {
						t.Errorf("start = %q, want none", start)
					}
				} else if ts, err := time.Parse(time.RFC3339, start); err != nil || ts.Before(before) || ts.After(time.Now().Add(-24*time.Hour)) {
					t.Errorf("start = %q, want about 24h ago", start)
				}
				w.Write([]byte(mockResponse))
			}))
			defer server.Close()

			res, err := NewVictoriaDB(server.URL, server.URL).QueryLogs(tt.query)
			if err != nil {
				t.Fatalf("Failed to query logs: %v", err)
			}
			if !strings.Contains(res, "wifid") {
				t.Fatalf("Expected results to contain wifid, got: %s", res)
			}
		})
	}
}

func TestVictoriaDB_InsertMetricSamples(t *testing.T) {
	var requests int
	var lines []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		lines = append(lines, strings.Split(strings.TrimSpace(string(body)), "\n")...)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	ts := time.Date(2026, 11, 27, 14, 0, 0, 0, time.UTC)
	samples := make([]MetricSample, maxSamplesPerRequest+1)
	for i := range samples {
		samples[i] = MetricSample{Name: "m", Value: 12345678901, Labels: map[string]string{"b": `C:\x`, "a": "1"}, Time: ts}
	}
	if err := NewVictoriaDB(server.URL, server.URL).InsertMetricSamples(samples); err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(lines) != len(samples) {
		t.Fatalf("requests=%d lines=%d", requests, len(lines))
	}
	want := `m{a="1",b="C:\\x"} 12345678901 1795788000000`
	if lines[0] != want {
		t.Fatalf("got %q, want %q", lines[0], want)
	}
}
