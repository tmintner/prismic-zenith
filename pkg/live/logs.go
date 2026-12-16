package live

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// LogQuery selects entries from the OS log. Filters are ANDed.
type LogQuery struct {
	Start, End time.Time // End zero means now
	Level      string    // "", error (error+fault/critical), fault, warning, info, debug, default
	Process    string    // macOS process name, Windows event provider; exact, case-insensitive
	Subsystem  string    // macOS subsystem (substring), Windows channel (exact)
	Category   string    // macOS category (exact)
	Contains   string    // message substring, case-insensitive
	Predicate  string    // macOS only: extra raw `log show` predicate
	Channels   []string  // Windows only: event log channels (default System, Application)
	Limit      int       // newest entries to return
	StatsBy    string    // "", process, subsystem, category, level: count instead of listing
	Timeout    time.Duration
}

// LogEntry is one log line.
type LogEntry struct {
	Time      string `json:"time"`
	Process   string `json:"process"`
	PID       int    `json:"pid,omitempty"`
	Subsystem string `json:"subsystem,omitempty"`
	Category  string `json:"category,omitempty"`
	Level     string `json:"level,omitempty"`
	EventID   int    `json:"event_id,omitempty"`
	Message   string `json:"message"`
}

// StatCount is one group of a stats query.
type StatCount struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

// LogResult is the outcome of QueryLogs. Entries are newest first.
type LogResult struct {
	Source    string      `json:"source"`
	Start     string      `json:"start"`
	End       string      `json:"end"`
	Filter    string      `json:"filter,omitempty"`
	Matched   int         `json:"matched"`
	Entries   []LogEntry  `json:"entries,omitempty"`
	Stats     []StatCount `json:"stats,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
	Note      string      `json:"note,omitempty"`
}

// ValidStatsBy lists the accepted LogQuery.StatsBy values.
var ValidStatsBy = []string{"process", "subsystem", "category", "level"}

// ValidLevels lists the accepted LogQuery.Level values.
var ValidLevels = []string{"error", "fault", "warning", "info", "debug", "default"}

// Validate checks the query fields and fills defaults.
func (q *LogQuery) Validate(now time.Time) error {
	if q.End.IsZero() {
		q.End = now
	}
	if q.Start.IsZero() {
		q.Start = q.End.Add(-15 * time.Minute)
	}
	if !q.Start.Before(q.End) {
		return fmt.Errorf("start must be before end")
	}
	if q.Level != "" && !contains(ValidLevels, q.Level) {
		return fmt.Errorf("level must be one of %s", strings.Join(ValidLevels, ", "))
	}
	if q.StatsBy != "" && !contains(ValidStatsBy, q.StatsBy) {
		return fmt.Errorf("stats must be one of %s", strings.Join(ValidStatsBy, ", "))
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if q.Timeout <= 0 {
		q.Timeout = 60 * time.Second
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// collector keeps the newest Limit matching entries (input arrives oldest
// first on macOS) or counts them by key.
type collector struct {
	q       *LogQuery
	matched int
	ring    []LogEntry
	next    int
	counts  map[string]int
}

func newCollector(q *LogQuery) *collector {
	return &collector{q: q, counts: map[string]int{}}
}

func (c *collector) add(e LogEntry) {
	c.matched++
	if c.q.StatsBy != "" {
		var k string
		switch c.q.StatsBy {
		case "process":
			k = e.Process
		case "subsystem":
			k = e.Subsystem
		case "category":
			k = e.Category
		case "level":
			k = e.Level
		}
		if k == "" {
			k = "(none)"
		}
		c.counts[k]++
		return
	}
	if len(c.ring) < c.q.Limit {
		c.ring = append(c.ring, e)
		return
	}
	c.ring[c.next] = e
	c.next = (c.next + 1) % c.q.Limit
}

// newestFirst returns the kept entries, newest first, assuming they were added
// oldest first.
func (c *collector) newestFirst() []LogEntry {
	n := len(c.ring)
	out := make([]LogEntry, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, c.ring[(c.next-1-i+2*n)%n])
	}
	return out
}

func (c *collector) stats() []StatCount {
	out := make([]StatCount, 0, len(c.counts))
	for k, v := range c.counts {
		out = append(out, StatCount{Key: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// String formats a log result compactly for LLM prompts.
func (r *LogResult) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %s to %s, filter %q: %d matching entries\n", r.Source, r.Start, r.End, r.Filter, r.Matched)
	for _, s := range r.Stats {
		fmt.Fprintf(&b, "  %s: %d\n", s.Key, s.Count)
	}
	for _, e := range r.Entries {
		msg := e.Message
		if len(msg) > 300 {
			msg = msg[:300] + "..."
		}
		fmt.Fprintf(&b, "  %s %s [%s] %s\n", e.Time, e.Process, e.Level, msg)
	}
	if r.Note != "" {
		fmt.Fprintf(&b, "Note: %s\n", r.Note)
	}
	return b.String()
}
