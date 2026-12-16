package llm

import (
	"fmt"
	"testing"
)

func TestCleanQuery(t *testing.T) {
	cases := map[string]string{
		"LIVE:processes CPU":                                     "LIVE:processes cpu",
		"`live:system`":                                          "LIVE:system",
		"Here you go:\nLOG:last=1h level=error":                  "LOG:last=1h level=error",
		"SQL:SELECT AVG(value) FROM metrics;":                    "SQL:SELECT AVG(value) FROM metrics",
		"```sql\nSELECT name\nFROM metrics\nLIMIT 5;\n```":       "SQL:SELECT name FROM metrics LIMIT 5",
		"<think>hmm LIVE:system</think>\nSQL:SELECT 1":           "SQL:SELECT 1",
		"METRIC:SELECT 1":                                        "SQL:SELECT 1",
		"-> LIVE:processes memory":                               "LIVE:processes memory",
		"Request: `LOG:level=error`":                             "LOG:level=error",
		"avg(cpu_usage_pct)":                                     "SQL:avg(cpu_usage_pct)",
		"SQL:SELECT process_name\n  FROM metrics\n\nExplanation": "SQL:SELECT process_name FROM metrics",
	}
	for in, want := range cases {
		if got := CleanQuery(in); got != want {
			t.Errorf("CleanQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseKV(t *testing.T) {
	got := ParseKV(`last=1h level=error contains="link down" process='kernel' Limit=5`)
	want := map[string]string{"last": "1h", "level": "error", "contains": "link down", "process": "kernel", "limit": "5"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("ParseKV = %v, want %v", got, want)
	}
	if got := ParseKV(""); len(got) != 0 {
		t.Errorf("empty: %v", got)
	}
	if got := ParseKV(`contains="unterminated`); got["contains"] != "unterminated" {
		t.Errorf("unterminated: %v", got)
	}
}
