package live

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func logShowLine(i int) string {
	return fmt.Sprintf(`{"timestamp":"2026-11-28 22:43:27.%06d-0600","eventType":"logEvent","messageType":"Error","processID":%d,"processImagePath":"\/usr\/libexec\/p%d","subsystem":"s","category":"c","eventMessage":"message %d","backtrace":{"frames":[]}}`, i, i, i%3, i)
}

func TestParseLogShow(t *testing.T) {
	var lines []string
	for i := 0; i < 7; i++ {
		lines = append(lines, logShowLine(i))
	}
	lines = append(lines, "not json", "", `{"count":7,"finished":1}`)
	var got []LogEntry
	if err := parseLogShow(strings.NewReader(strings.Join(lines, "\n")), func(e LogEntry) { got = append(got, e) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 7 {
		t.Fatalf("%d entries, want 7", len(got))
	}
	want := LogEntry{Time: "2026-11-28T22:43:27.000-06:00", Process: "p0", PID: 0, Subsystem: "s", Category: "c", Level: "error", Message: "message 0"}
	if got[0] != want {
		t.Errorf("entry 0 = %+v, want %+v", got[0], want)
	}
	if got[2].Process != "p2" || got[2].Time != "2026-11-28T22:43:27.000-06:00" && !strings.HasPrefix(got[2].Time, "2026-11-28T22:43:27") {
		t.Errorf("entry 2 = %+v", got[2])
	}
}

func TestCollectorKeepsNewest(t *testing.T) {
	q := &LogQuery{Limit: 3}
	c := newCollector(q)
	for i := 0; i < 8; i++ {
		c.add(LogEntry{Message: fmt.Sprint(i)})
	}
	var msgs []string
	for _, e := range c.newestFirst() {
		msgs = append(msgs, e.Message)
	}
	if c.matched != 8 || fmt.Sprint(msgs) != "[7 6 5]" {
		t.Errorf("matched %d, newest %v; want 8, [7 6 5]", c.matched, msgs)
	}

	c = newCollector(&LogQuery{Limit: 5})
	c.add(LogEntry{Message: "a"})
	c.add(LogEntry{Message: "b"})
	if got := c.newestFirst(); len(got) != 2 || got[0].Message != "b" {
		t.Errorf("partial ring = %+v", got)
	}

	c = newCollector(&LogQuery{Limit: 5, StatsBy: "process"})
	for _, p := range []string{"a", "b", "a", "", "a", "b"} {
		c.add(LogEntry{Process: p})
	}
	if got := fmt.Sprint(c.stats()); got != "[{a 3} {b 2} {(none) 1}]" {
		t.Errorf("stats %s", got)
	}
}

func TestBuildPredicate(t *testing.T) {
	q := LogQuery{Level: "error", Process: "kernel", Contains: `say "hi"`, Subsystem: "com.apple.wifi", Predicate: "senderImagePath CONTAINS 'x'"}
	want := `(messageType == error OR messageType == fault) AND process ==[c] "kernel" AND subsystem CONTAINS[c] "com.apple.wifi" AND eventMessage CONTAINS[c] "say \"hi\"" AND (senderImagePath CONTAINS 'x')`
	if got := BuildPredicate(q); got != want {
		t.Errorf("predicate\n got %s\nwant %s", got, want)
	}
	if got := BuildPredicate(LogQuery{}); got != "" {
		t.Errorf("empty predicate = %q", got)
	}
	args := strings.Join(logShowArgs(LogQuery{Level: "debug", Start: time.Unix(0, 0), End: time.Unix(60, 0)}), " ")
	if !strings.Contains(args, "--info --debug --predicate messageType == debug") {
		t.Errorf("args %s", args)
	}
}

func TestValidate(t *testing.T) {
	now := time.Now()
	q := LogQuery{}
	if err := q.Validate(now); err != nil || q.End != now || now.Sub(q.Start) != 15*time.Minute || q.Limit != 100 {
		t.Errorf("defaults: %+v %v", q, err)
	}
	for _, bad := range []LogQuery{{Level: "loud"}, {StatsBy: "pid"}, {Start: now, End: now.Add(-time.Hour)}} {
		if err := bad.Validate(now); err == nil {
			t.Errorf("Validate(%+v) accepted", bad)
		}
	}
}

// TestQueryLogsLive runs the real OS log query.
func TestQueryLogsLive(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("no live logs on " + runtime.GOOS)
	}
	if testing.Short() {
		t.Skip("short")
	}
	ctx := t.Context()
	res, err := QueryLogs(ctx, LogQuery{Start: time.Now().Add(-2 * time.Minute), Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) > 5 {
		t.Errorf("%d entries, limit 5", len(res.Entries))
	}
	for i := 1; i < len(res.Entries); i++ {
		if res.Entries[i].Time > res.Entries[i-1].Time {
			t.Errorf("entries not newest first: %s after %s", res.Entries[i].Time, res.Entries[i-1].Time)
		}
	}
	stats, err := QueryLogs(ctx, LogQuery{Start: time.Now().Add(-2 * time.Minute), StatsBy: "process"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d entries in 2 min; %d processes; latest %+v", stats.Matched, len(stats.Stats), res.Entries)
}

func TestProcessesLive(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	l, err := Processes(t.Context(), ProcOptions{Limit: 5, Sample: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Processes) == 0 || len(l.Processes) > 5 || l.Total == 0 {
		t.Fatalf("%+v", l)
	}
	g, err := Processes(t.Context(), ProcOptions{Limit: 50, Sort: "memory", ByName: true, Sample: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(g.Processes); i++ {
		if g.Processes[i].MemoryMB > g.Processes[i-1].MemoryMB {
			t.Errorf("not sorted by memory at %d", i)
		}
	}
	t.Log(l.String(), "unreadable:", l.Unreadable)
}

func TestSnapshotLive(t *testing.T) {
	s, err := Snapshot(t.Context(), 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if s.Memory.TotalMB == 0 || len(s.Volumes) == 0 {
		t.Errorf("%+v", s)
	}
	t.Logf("%+v", s)
}
