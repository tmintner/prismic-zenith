// Package dataapi exposes read-only access to this machine's state without
// any LLM involvement. Clients such as the Claude Code skill call it and do
// the analysis themselves.
//
// Live (read from the OS at request time):
//
//	/data/live/system      CPU, memory, swap, load, uptime, volumes, network rates   (sample)
//	/data/live/processes   top processes by CPU or memory over a short sample        (sort, limit, name, by, sample)
//	/data/live/logs        the OS's own log: macOS `log show`, Windows Event Log      (last|start,end, level, process,
//	                       subsystem, category, contains, predicate, channel, limit, stats, timeout)
//
// History (what Zenith recorded every collect_interval, in SQLite):
//
//	/data/history/sql      one read-only SELECT over the metrics view               (q, limit)
//	/data/history/names    recorded metrics with sample counts and time range
//
// Other:
//
//	/data/schema           what is available and how to query it
//	/data/disk/scan        latest folder size scan report (RegisterDiskScan)
package dataapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"zenith/pkg/config"
	"zenith/pkg/db"
	"zenith/pkg/live"
)

const (
	defaultSQLLimit = 1000
	maxSQLLimit     = 20000
	sqlTimeout      = 30 * time.Second
	maxLogLimit     = 5000
	maxLogWindow    = 7 * 24 * time.Hour
	maxLogTimeout   = 5 * time.Minute
	maxProcLimit    = 500
	maxSample       = 10 * time.Second
)

// History is the subset of db.Store the API needs.
type History interface {
	Query(ctx context.Context, q string, maxRows int) (*db.QueryResult, error)
	Names(ctx context.Context) ([]db.NameInfo, error)
}

// Live reads current state; nil fields use the pkg/live implementations.
type Live struct {
	System    func(ctx context.Context, sample time.Duration) (*live.System, error)
	Processes func(ctx context.Context, opts live.ProcOptions) (*live.ProcList, error)
	Logs      func(ctx context.Context, q live.LogQuery) (*live.LogResult, error)
}

func (l *Live) fill() {
	if l.System == nil {
		l.System = live.Snapshot
	}
	if l.Processes == nil {
		l.Processes = live.Processes
	}
	if l.Logs == nil {
		l.Logs = live.QueryLogs
	}
}

// Register adds the /data/ endpoints to mux.
func Register(mux *http.ServeMux, hist History, lv Live) {
	lv.fill()
	h := &handler{hist: hist, live: lv, now: time.Now}
	mux.HandleFunc("/data/schema", h.handle(h.schema, http.MethodGet))
	mux.HandleFunc("/data/live/system", h.handle(h.liveSystem, http.MethodGet))
	mux.HandleFunc("/data/live/processes", h.handle(h.liveProcesses, http.MethodGet))
	mux.HandleFunc("/data/live/logs", h.handle(h.liveLogs, http.MethodGet))
	mux.HandleFunc("/data/history/sql", h.handle(h.historySQL, http.MethodGet, http.MethodPost))
	mux.HandleFunc("/data/history/names", h.handle(h.historyNames, http.MethodGet))
}

type handler struct {
	hist History
	live Live
	now  func() time.Time
}

type badRequest string

func (e badRequest) Error() string { return string(e) }

func badf(format string, a ...any) error { return badRequest(fmt.Sprintf(format, a...)) }

func (h *handler) handle(fn func(w http.ResponseWriter, r *http.Request) error, methods ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok := false
		for _, m := range methods {
			ok = ok || r.Method == m
		}
		if !ok {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed, use "+strings.Join(methods, " or "))
			return
		}
		if err := fn(w, r); err != nil {
			status := http.StatusInternalServerError
			var br badRequest
			if errors.As(err, &br) || errors.Is(err, db.ErrBadQuery) {
				status = http.StatusBadRequest
			}
			writeError(w, status, err.Error())
		}
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"status": "error", "error": msg})
}

func writeJSON(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(v)
}

// parseTime accepts "now", a duration ago (2h, -30m, 7d), unix seconds,
// RFC 3339, or local "2006-01-02 15:04[:05]".
func (h *handler) parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "now" {
		return h.now(), nil
	}
	if d, err := config.ParseDuration(s); err == nil && d > 0 {
		return h.now().Add(-d), nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		var t time.Time
		var err error
		if layout == time.RFC3339Nano {
			t, err = time.Parse(layout, s)
		} else {
			t, err = time.ParseInLocation(layout, s, time.Local)
		}
		if err == nil {
			return t, nil
		}
	}
	return time.Time{}, badf("invalid time %q: use now, a duration ago (2h, 7d), unix seconds, RFC 3339 or YYYY-MM-DD HH:MM", s)
}

func intParam(r *http.Request, name string, def, maxV int) (int, error) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, badf("parameter %q must be a positive integer", name)
	}
	return min(n, maxV), nil
}

func durationParam(r *http.Request, name string, def, maxV time.Duration) (time.Duration, error) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return def, nil
	}
	d, err := config.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, badf("parameter %q must be a duration such as 2s or 1m", name)
	}
	return min(d, maxV), nil
}

func (h *handler) liveSystem(w http.ResponseWriter, r *http.Request) error {
	sample, err := durationParam(r, "sample", time.Second, maxSample)
	if err != nil {
		return err
	}
	s, err := h.live.System(r.Context(), sample)
	if err != nil {
		return err
	}
	return writeJSON(w, s)
}

func (h *handler) liveProcesses(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	opts := live.ProcOptions{Sort: q.Get("sort"), Name: q.Get("name")}
	switch opts.Sort {
	case "", "cpu", "memory":
	default:
		return badf(`parameter "sort" must be cpu or memory`)
	}
	switch q.Get("by") {
	case "", "pid":
	case "name":
		opts.ByName = true
	default:
		return badf(`parameter "by" must be pid or name`)
	}
	var err error
	if opts.Limit, err = intParam(r, "limit", 15, maxProcLimit); err != nil {
		return err
	}
	if opts.Sample, err = durationParam(r, "sample", time.Second, maxSample); err != nil {
		return err
	}
	l, err := h.live.Processes(r.Context(), opts)
	if err != nil {
		return err
	}
	return writeJSON(w, l)
}

// logQuery builds a live.LogQuery from request parameters.
func (h *handler) logQuery(r *http.Request) (live.LogQuery, error) {
	p := r.URL.Query()
	q := live.LogQuery{
		Level:     strings.ToLower(p.Get("level")),
		Process:   p.Get("process"),
		Subsystem: p.Get("subsystem"),
		Category:  p.Get("category"),
		Contains:  p.Get("contains"),
		Predicate: p.Get("predicate"),
		StatsBy:   p.Get("stats"),
	}
	if c := p.Get("channel"); c != "" {
		q.Channels = strings.Split(c, ",")
	}
	var err error
	if s := p.Get("end"); s != "" {
		if q.End, err = h.parseTime(s); err != nil {
			return q, err
		}
	} else {
		q.End = h.now()
	}
	switch {
	case p.Get("start") != "" && p.Get("last") != "":
		return q, badf("use start or last, not both")
	case p.Get("start") != "":
		if q.Start, err = h.parseTime(p.Get("start")); err != nil {
			return q, err
		}
	default:
		last := "15m"
		if s := p.Get("last"); s != "" {
			last = s
		}
		d, err := config.ParseDuration(last)
		if err != nil || d <= 0 {
			return q, badf(`parameter "last" must be a duration such as 15m, 2h or 1d`)
		}
		q.Start = q.End.Add(-d)
	}
	if q.End.Sub(q.Start) > maxLogWindow {
		return q, badf("the log window can be at most 7d; query a shorter range (and use stats to count)")
	}
	if q.Limit, err = intParam(r, "limit", 100, maxLogLimit); err != nil {
		return q, err
	}
	if q.Timeout, err = durationParam(r, "timeout", 60*time.Second, maxLogTimeout); err != nil {
		return q, err
	}
	if err := q.Validate(h.now()); err != nil {
		return q, badRequest(err.Error())
	}
	return q, nil
}

func (h *handler) liveLogs(w http.ResponseWriter, r *http.Request) error {
	q, err := h.logQuery(r)
	if err != nil {
		return err
	}
	res, err := h.live.Logs(r.Context(), q)
	if err != nil {
		return err
	}
	return writeJSON(w, res)
}

func (h *handler) historySQL(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query().Get("q")
	if r.Method == http.MethodPost {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			if err := r.ParseForm(); err != nil {
				return badRequest(err.Error())
			}
			q = r.PostForm.Get("q")
		} else {
			b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				return err
			}
			q = string(b)
		}
	}
	if strings.TrimSpace(q) == "" {
		return badf(`missing SQL: pass parameter "q" (or POST the query as the body)`)
	}
	limit, err := intParam(r, "limit", defaultSQLLimit, maxSQLLimit)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), sqlTimeout)
	defer cancel()
	res, err := h.hist.Query(ctx, q, limit)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return badf("query ran longer than %s; filter by name and ts first", sqlTimeout)
		}
		return err
	}
	return writeJSON(w, res)
}

func (h *handler) historyNames(w http.ResponseWriter, r *http.Request) error {
	names, err := h.hist.Names(r.Context())
	if err != nil {
		return err
	}
	return writeJSON(w, names)
}

func (h *handler) schema(w http.ResponseWriter, r *http.Request) error {
	return writeJSON(w, Schema)
}

// RegisterDiskScan serves the latest folder scan report (written by the disk
// scanner to reportPath) at /data/disk/scan.
func RegisterDiskScan(mux *http.ServeMux, reportPath string) {
	mux.HandleFunc("/data/disk/scan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed, use GET")
			return
		}
		data, err := os.ReadFile(reportPath)
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "no folder scan yet: the first scan runs when zenith-server starts and can take several minutes (disk_scan_interval may be off)")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
}
