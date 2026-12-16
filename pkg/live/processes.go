package live

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// Proc is one process (or, grouped by name, all processes of one name).
type Proc struct {
	PID      int32   `json:"pid,omitempty"`
	Name     string  `json:"name"`
	Count    int     `json:"count,omitempty"` // processes in the group (by=name)
	User     string  `json:"user,omitempty"`
	CPUPct   float64 `json:"cpu_pct"` // percent of one core during the sample
	MemoryMB float64 `json:"memory_mb"`
	Started  string  `json:"started,omitempty"`
}

// ProcOptions selects and orders processes.
type ProcOptions struct {
	Sort   string        // "cpu" (default) or "memory"
	Limit  int           // default 15
	Name   string        // case-insensitive substring filter
	ByName bool          // sum processes that share a name
	Sample time.Duration // CPU sample length, default 1s
}

// ProcList is the result of Processes.
type ProcList struct {
	Time          string  `json:"time"`
	SampleSeconds float64 `json:"sample_seconds"`
	Total         int     `json:"total_processes"`
	Unreadable    int     `json:"unreadable,omitempty"` // processes whose usage could not be read (permissions)
	Sort          string  `json:"sort"`
	Processes     []Proc  `json:"processes"`
}

type cpuMark struct {
	total  float64 // user + system CPU seconds
	create int64   // process create time, ms: detects a reused pid
}

// CPUTracker measures per-process CPU use between successive calls.
type CPUTracker struct {
	mu   sync.Mutex
	prev map[int32]cpuMark
	at   time.Time
}

// ProcSample is one process as seen by CPUTracker.Measure.
type ProcSample struct {
	Proc   *process.Process
	CPUPct float64 // percent of one core since the previous Measure; -1 if unknown
}

// Measure lists processes and their CPU use (percent of one core) since the
// previous call. On the first call, and for processes that started since,
// CPUPct is -1.
func (t *CPUTracker) Measure(ctx context.Context) ([]ProcSample, error) {
	procs, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(t.at).Seconds()
	marks := make(map[int32]cpuMark, len(procs))
	out := make([]ProcSample, 0, len(procs))
	for _, p := range procs {
		s := ProcSample{Proc: p, CPUPct: -1}
		if times, err := p.TimesWithContext(ctx); err == nil {
			create, _ := p.CreateTimeWithContext(ctx)
			m := cpuMark{total: times.User + times.System, create: create}
			marks[p.Pid] = m
			if old, ok := t.prev[p.Pid]; ok && old.create == m.create && elapsed > 0 && m.total >= old.total {
				s.CPUPct = (m.total - old.total) / elapsed * 100
			}
		}
		out = append(out, s)
	}
	t.prev, t.at = marks, now
	return out, nil
}

// Processes samples CPU use over opts.Sample and returns the top processes.
func Processes(ctx context.Context, opts ProcOptions) (*ProcList, error) {
	if opts.Sample <= 0 {
		opts.Sample = time.Second
	}
	if opts.Limit <= 0 {
		opts.Limit = 15
	}
	if opts.Sort != "memory" {
		opts.Sort = "cpu"
	}
	var t CPUTracker
	if _, err := t.Measure(ctx); err != nil {
		return nil, err
	}
	select {
	case <-time.After(opts.Sample):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	samples, err := t.Measure(ctx)
	if err != nil {
		return nil, err
	}

	list := &ProcList{Time: time.Now().Format(time.RFC3339), SampleSeconds: opts.Sample.Seconds(), Total: len(samples), Sort: opts.Sort}
	filter := strings.ToLower(opts.Name)
	var procs []Proc
	handles := map[int32]*process.Process{}
	for _, s := range samples {
		name, err := s.Proc.NameWithContext(ctx)
		if err != nil || name == "" {
			list.Unreadable++
			continue
		}
		name = filepath.Base(name)
		if filter != "" && !strings.Contains(strings.ToLower(name), filter) {
			continue
		}
		p := Proc{PID: s.Proc.Pid, Name: name, CPUPct: max(s.CPUPct, 0)}
		if m, err := s.Proc.MemoryInfoWithContext(ctx); err == nil {
			p.MemoryMB = float64(m.RSS) / mb
		} else if s.CPUPct < 0 {
			list.Unreadable++
		}
		procs = append(procs, p)
		handles[p.PID] = s.Proc
	}
	if opts.ByName {
		procs = groupByName(procs)
	}
	sortProcs(procs, opts.Sort)
	if len(procs) > opts.Limit {
		procs = procs[:opts.Limit]
	}
	for i := range procs {
		p := &procs[i]
		p.CPUPct, p.MemoryMB = round(p.CPUPct), round(p.MemoryMB)
		if h := handles[p.PID]; h != nil && !opts.ByName {
			p.User, _ = h.UsernameWithContext(ctx)
			if ms, err := h.CreateTimeWithContext(ctx); err == nil && ms > 0 {
				p.Started = time.UnixMilli(ms).Format(time.RFC3339)
			}
		}
	}
	if procs == nil {
		procs = []Proc{}
	}
	list.Processes = procs
	return list, nil
}

func groupByName(procs []Proc) []Proc {
	idx := map[string]int{}
	var out []Proc
	for _, p := range procs {
		i, ok := idx[p.Name]
		if !ok {
			idx[p.Name] = len(out)
			out = append(out, Proc{Name: p.Name})
			i = len(out) - 1
		}
		out[i].Count++
		out[i].CPUPct += p.CPUPct
		out[i].MemoryMB += p.MemoryMB
	}
	return out
}

func sortProcs(procs []Proc, by string) {
	sort.SliceStable(procs, func(i, j int) bool {
		a, b := procs[i], procs[j]
		if by == "memory" {
			if a.MemoryMB != b.MemoryMB {
				return a.MemoryMB > b.MemoryMB
			}
			return a.CPUPct > b.CPUPct
		}
		if a.CPUPct != b.CPUPct {
			return a.CPUPct > b.CPUPct
		}
		return a.MemoryMB > b.MemoryMB
	})
}

// String formats a process list compactly for LLM prompts.
func (l *ProcList) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Top processes by %s at %s (%.1fs sample, %d processes):\n", l.Sort, l.Time, l.SampleSeconds, l.Total)
	for _, p := range l.Processes {
		if p.Count > 0 {
			fmt.Fprintf(&b, "  %s (x%d): cpu %.1f%%, memory %.0f MB\n", p.Name, p.Count, p.CPUPct, p.MemoryMB)
		} else {
			fmt.Fprintf(&b, "  %s (pid %d): cpu %.1f%%, memory %.0f MB\n", p.Name, p.PID, p.CPUPct, p.MemoryMB)
		}
	}
	return b.String()
}
