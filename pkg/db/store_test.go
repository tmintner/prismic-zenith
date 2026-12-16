package db

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestInsertAndQuery(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	t0 := time.Unix(1_700_000_000, 0)
	err := s.InsertMetricSamples([]MetricSample{
		{Name: "process_cpu_pct", Value: 12.5, Labels: map[string]string{"process_name": "Safari", "pid": "42"}, Time: t0},
		{Name: "process_cpu_pct", Value: 30, Labels: map[string]string{"pid": "42", "process_name": "Safari"}, Time: t0.Add(5 * time.Minute)},
		{Name: "process_cpu_pct", Value: 3, Labels: map[string]string{"process_name": "Mail", "pid": "7"}, Time: t0},
		{Name: "cpu_usage_pct", Value: 20, Time: t0},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Same series and second: replaced, not duplicated.
	if err := s.InsertMetricSamples([]MetricSample{{Name: "cpu_usage_pct", Value: 25, Time: t0}}); err != nil {
		t.Fatal(err)
	}

	res, err := s.Query(ctx, `SELECT process_name, pid, MAX(value) AS peak FROM metrics
		WHERE name = 'process_cpu_pct' GROUP BY process_name ORDER BY peak DESC`, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || res.Rows[0][0] != "Safari" || res.Rows[0][1] != int64(42) || res.Rows[0][2] != 30.0 {
		t.Errorf("rows %v", res.Rows)
	}

	res, err = s.Query(ctx, "SELECT COUNT(*), MAX(value) FROM metrics WHERE name = 'cpu_usage_pct';", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows[0][0] != int64(1) || res.Rows[0][1] != 25.0 {
		t.Errorf("cpu rows %v, want one replaced sample of 25", res.Rows)
	}

	var series int
	s.w.QueryRow("SELECT COUNT(*) FROM series").Scan(&series)
	if series != 3 {
		t.Errorf("%d series, want 3 (label order must not matter)", series)
	}

	names, err := s.Names(ctx)
	if err != nil || len(names) != 2 || names[1].Name != "process_cpu_pct" || names[1].Samples != 3 {
		t.Errorf("names %+v, %v", names, err)
	}

	txt, err := s.QueryText(ctx, "SELECT name, value FROM metrics WHERE name = 'cpu_usage_pct'", 10)
	if err != nil || txt != "name\tvalue\ncpu_usage_pct\t25\n" {
		t.Errorf("QueryText = %q, %v", txt, err)
	}
}

func TestQueryLimitsAndReadOnly(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	var samples []MetricSample
	for i := 0; i < 20; i++ {
		samples = append(samples, MetricSample{Name: "m", Value: float64(i), Time: time.Unix(int64(1000+i), 0)})
	}
	if err := s.InsertMetricSamples(samples); err != nil {
		t.Fatal(err)
	}
	res, err := s.Query(ctx, "SELECT value FROM metrics ORDER BY ts", 5)
	if err != nil || len(res.Rows) != 5 || !res.Truncated {
		t.Errorf("rows %d truncated %v err %v, want 5 rows truncated", len(res.Rows), res != nil && res.Truncated, err)
	}

	bad := []string{
		"DELETE FROM samples",
		"SELECT 1; DELETE FROM samples",
		"ATTACH DATABASE '/tmp/x.db' AS x",
		"select * from pragma_table_info('samples') where 0; pragma writable_schema=1",
		"",
		"WITH x AS (SELECT 1) DELETE FROM samples",
	}
	for _, q := range bad {
		if _, err := s.Query(ctx, q, 10); !errors.Is(err, ErrBadQuery) {
			t.Errorf("Query(%q) err = %v, want ErrBadQuery", q, err)
		}
	}
	var n int
	s.w.QueryRow("SELECT COUNT(*) FROM samples").Scan(&n)
	if n != 20 {
		t.Errorf("%d samples left, want 20", n)
	}
	if _, err := s.Query(ctx, "SELECT nope FROM metrics", 10); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("syntax error not reported: %v", err)
	}
}

func TestPrune(t *testing.T) {
	s := openTest(t)
	old, recent := time.Unix(1000, 0), time.Unix(5000, 0)
	s.InsertMetricSamples([]MetricSample{
		{Name: "gone", Value: 1, Time: old},
		{Name: "kept", Value: 1, Time: old},
		{Name: "kept", Value: 2, Time: recent},
	})
	n, err := s.Prune(time.Unix(2000, 0))
	if err != nil || n != 2 {
		t.Fatalf("pruned %d, %v; want 2", n, err)
	}
	var series int
	s.w.QueryRow("SELECT COUNT(*) FROM series").Scan(&series)
	if series != 1 {
		t.Errorf("%d series left, want 1", series)
	}
	// The cache was cleared, so a pruned series is recreated, not orphaned.
	if err := s.InsertMetricSamples([]MetricSample{{Name: "gone", Value: 3, Time: recent}}); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Query(context.Background(), "SELECT value FROM metrics WHERE name = 'gone'", 10)
	if len(res.Rows) != 1 {
		t.Errorf("recreated series rows %v", res.Rows)
	}
}
