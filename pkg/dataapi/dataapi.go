// Package dataapi exposes read-only access to the raw metrics and logs that
// Zenith collects, without any LLM involvement. Clients such as the Claude
// Code skill write their own MetricsQL/LogsQL and analyze the results
// themselves.
//
// Endpoints (all GET):
//
//	/data/schema               what Zenith collects and how to query it
//	/data/metrics/query        VictoriaMetrics instant query    (query, time, step)
//	/data/metrics/query_range  VictoriaMetrics range query      (query, start, end, step; default last 1h, 5m)
//	/data/metrics/names        metric names that have data      (start, end)
//	/data/metrics/label_values values of one label              (label, match, start, end)
//	/data/logs/query           VictoriaLogs LogsQL query        (query, start, end, limit; default last 24h, 200)
//	/data/logs/field_values    values of one log field          (field, query, start, end, limit)
//	/data/disk/scan            latest folder size scan report (RegisterDiskScan)
//
// Responses are passed through from VictoriaMetrics/VictoriaLogs unchanged
// (Prometheus-style JSON for metrics, NDJSON for logs).
package dataapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"zenith/pkg/db"
)

const (
	// defaultStep matches VictoriaDB.QueryMetrics: a 70-minute lookback so
	// 5-minute and hourly (SRUM) samples are both found by instant queries.
	defaultStep = "4200"
	// defaultLogWindow applies when a logs request has no start time, since
	// VictoriaLogs otherwise searches all stored history.
	defaultLogWindow = 24 * time.Hour
	defaultLogLimit  = 200
	maxLogLimit      = 5000
)

var labelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// Source is the subset of db.VictoriaDB the data API needs.
type Source interface {
	RawMetricsGet(path string, params url.Values) (*db.RawResponse, error)
	RawLogsGet(path string, params url.Values) (*db.RawResponse, error)
}

// Register adds the /data/ endpoints to mux.
func Register(mux *http.ServeMux, src Source) {
	h := &handler{src: src, now: time.Now}
	mux.HandleFunc("/data/schema", h.get(h.schema))
	mux.HandleFunc("/data/metrics/query", h.get(h.metricsQuery))
	mux.HandleFunc("/data/metrics/query_range", h.get(h.metricsQueryRange))
	mux.HandleFunc("/data/metrics/names", h.get(h.metricNames))
	mux.HandleFunc("/data/metrics/label_values", h.get(h.labelValues))
	mux.HandleFunc("/data/logs/query", h.get(h.logsQuery))
	mux.HandleFunc("/data/logs/field_values", h.get(h.logFieldValues))
}

type handler struct {
	src Source
	now func() time.Time
}

type badRequest string

func (e badRequest) Error() string { return string(e) }

func (h *handler) get(fn func(w http.ResponseWriter, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed, use GET")
			return
		}
		if err := fn(w, r); err != nil {
			status := http.StatusBadGateway
			if _, ok := err.(badRequest); ok {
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

func relay(w http.ResponseWriter, resp *db.RawResponse, err error) error {
	if err != nil {
		return err
	}
	ct := resp.ContentType
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	if resp.Truncated {
		w.Header().Set("X-Zenith-Truncated", "true")
	}
	w.WriteHeader(resp.StatusCode)
	_, werr := w.Write(resp.Body)
	return werr
}

// pick copies the named query parameters that are present and non-empty.
// Time parameters (start, end, time) may also be relative to now, written as
// a Go duration with an optional leading "-" ("2h", "-30m", "7d" is not
// valid but "168h" is), or "now"; these are converted to RFC3339.
func (h *handler) pick(r *http.Request, names ...string) url.Values {
	in := r.URL.Query()
	out := url.Values{}
	for _, n := range names {
		v := in.Get(n)
		if v == "" {
			continue
		}
		if n == "start" || n == "end" || n == "time" {
			v = h.resolveTime(v)
		}
		out.Set(n, v)
	}
	return out
}

func (h *handler) resolveTime(v string) string {
	if v == "now" {
		return h.now().UTC().Format(time.RFC3339)
	}
	if d, err := time.ParseDuration(strings.TrimPrefix(v, "-")); err == nil && d > 0 {
		return h.now().Add(-d).UTC().Format(time.RFC3339)
	}
	return v // absolute: unix seconds or RFC3339, passed through
}

func require(p url.Values, name string) error {
	if p.Get(name) == "" {
		return badRequest(fmt.Sprintf("missing required parameter %q", name))
	}
	return nil
}

func (h *handler) metricsQuery(w http.ResponseWriter, r *http.Request) error {
	p := h.pick(r, "query", "time", "step")
	if err := require(p, "query"); err != nil {
		return err
	}
	if p.Get("step") == "" {
		p.Set("step", defaultStep)
	}
	resp, err := h.src.RawMetricsGet("/api/v1/query", p)
	return relay(w, resp, err)
}

func (h *handler) metricsQueryRange(w http.ResponseWriter, r *http.Request) error {
	p := h.pick(r, "query", "start", "end", "step")
	if err := require(p, "query"); err != nil {
		return err
	}
	if p.Get("start") == "" {
		p.Set("start", h.resolveTime("1h"))
	}
	if p.Get("step") == "" {
		p.Set("step", "5m")
	}
	resp, err := h.src.RawMetricsGet("/api/v1/query_range", p)
	return relay(w, resp, err)
}

func (h *handler) metricNames(w http.ResponseWriter, r *http.Request) error {
	resp, err := h.src.RawMetricsGet("/api/v1/label/__name__/values", h.pick(r, "start", "end"))
	return relay(w, resp, err)
}

func (h *handler) labelValues(w http.ResponseWriter, r *http.Request) error {
	label := r.URL.Query().Get("label")
	if !labelNameRE.MatchString(label) {
		return badRequest(`parameter "label" must be a label name such as process_name`)
	}
	p := h.pick(r, "start", "end")
	if m := r.URL.Query().Get("match"); m != "" {
		p.Set("match[]", m)
	}
	resp, err := h.src.RawMetricsGet("/api/v1/label/"+label+"/values", p)
	return relay(w, resp, err)
}

// logParams applies the default time window (unless the query has its own
// _time filter) and the result limit.
func (h *handler) logParams(r *http.Request, names ...string) (url.Values, error) {
	p := h.pick(r, append(names, "start", "end", "limit")...)
	if p.Get("start") == "" && !strings.Contains(p.Get("query"), "_time:") {
		p.Set("start", h.now().Add(-defaultLogWindow).UTC().Format(time.RFC3339))
	}
	limit := defaultLogLimit
	if s := p.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return nil, badRequest(`parameter "limit" must be a positive integer`)
		}
		limit = min(n, maxLogLimit)
	}
	p.Set("limit", strconv.Itoa(limit))
	return p, nil
}

func (h *handler) logsQuery(w http.ResponseWriter, r *http.Request) error {
	p, err := h.logParams(r, "query")
	if err != nil {
		return err
	}
	if err := require(p, "query"); err != nil {
		return err
	}
	resp, err := h.src.RawLogsGet("/select/logsql/query", p)
	return relay(w, resp, err)
}

func (h *handler) logFieldValues(w http.ResponseWriter, r *http.Request) error {
	p, err := h.logParams(r, "field", "query")
	if err != nil {
		return err
	}
	if err := require(p, "field"); err != nil {
		return err
	}
	if p.Get("query") == "" {
		p.Set("query", "*")
	}
	resp, err := h.src.RawLogsGet("/select/logsql/field_values", p)
	return relay(w, resp, err)
}

func (h *handler) schema(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(Schema)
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
