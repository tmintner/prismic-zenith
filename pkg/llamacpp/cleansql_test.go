package llamacpp

import "testing"

func TestCleanSQLStripsTimeFilters(t *testing.T) {
	cases := map[string]string{
		"LOG:processName:\"wifid\" AND timestamp > now - 24h": "LOG:processName:\"wifid\"",
		"LOG:eventMessage:\"error\" AND @timestamp:24h":       "LOG:eventMessage:\"error\"",
		"LOG:eventMessage:\"error\" and _time:1d":             "LOG:eventMessage:\"error\"",
		"LOG:processName:\"kernel\" _time:5m":                 "LOG:processName:\"kernel\"",
		"METRIC:avg(cpu_usage_pct)":                           "METRIC:avg(cpu_usage_pct)",
	}
	for in, want := range cases {
		if got := cleanSQL(in); got != want {
			t.Errorf("cleanSQL(%q) = %q, want %q", in, got, want)
		}
	}
}
