package claude

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCleanSQL(t *testing.T) {
	cases := map[string]string{
		"METRIC:avg(cpu_usage_pct)":                     "METRIC:avg(cpu_usage_pct)",
		"```\nMETRIC:topk(5, process_cpu_pct)\n```":     "METRIC:topk(5, process_cpu_pct)",
		"`LOG:eventMessage:\"error\"`":                  "LOG:eventMessage:\"error\"",
		"LOG:processName:\"wifid\" AND timestamp > now": "LOG:processName:\"wifid\"",
		"Here you go:\nMETRIC:avg(memory_used_mb)":      "METRIC:avg(memory_used_mb)",
	}
	for in, want := range cases {
		if got := cleanSQL(in); got != want {
			t.Errorf("cleanSQL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenerateSQL(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("X-Api-Key") != "test-key" && r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("missing api key header; headers: %v", r.Header)
		}
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5",
			"content":[{"type":"text","text":"METRIC:avg(cpu_usage_pct)"}],
			"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer srv.Close()

	c := NewClient(context.Background(), Config{APIKey: "test-key", BaseURL: srv.URL})
	got, err := c.GenerateSQL("average cpu")
	if err != nil {
		t.Fatal(err)
	}
	if got != "METRIC:avg(cpu_usage_pct)" {
		t.Errorf("got %q", got)
	}
	if body["model"] != DefaultModel {
		t.Errorf("model = %v, want %s", body["model"], DefaultModel)
	}
	if _, ok := body["fallbacks"]; ok {
		t.Errorf("fallbacks sent although RefusalFallback is false")
	}
}

func TestRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5",
			"content":[],"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber"},
			"usage":{"input_tokens":10,"output_tokens":0}}`)
	}))
	defer srv.Close()

	c := NewClient(context.Background(), Config{APIKey: "k", BaseURL: srv.URL, RefusalFallback: true})
	if _, err := c.GenerateRecommendations("data"); err == nil {
		t.Fatal("expected refusal error")
	}
}
