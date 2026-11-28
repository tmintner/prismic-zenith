package db

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type LogEntry struct {
	Timestamp    string `json:"timestamp"`
	ProcessID    int    `json:"processID"`
	ProcessName  string `json:"processName"`
	Subsystem    string `json:"subsystem"`
	Category     string `json:"category"`
	LogLevel     string `json:"messageType"`
	EventMessage string `json:"eventMessage"`
}

type VictoriaDB struct {
	MetricsURL string
	LogsURL    string
	Client     *http.Client
}

func NewVictoriaDB(metricsURL, logsURL string) *VictoriaDB {
	return &VictoriaDB{
		MetricsURL: metricsURL,
		LogsURL:    logsURL,
		Client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (v *VictoriaDB) InsertMetric(name string, value float64, labels map[string]string) error {
	return v.InsertMetricSamples([]MetricSample{{Name: name, Value: value, Labels: labels, Time: time.Now()}})
}

// MetricSample is one metric value at a specific point in time.
type MetricSample struct {
	Name   string
	Value  float64
	Labels map[string]string
	Time   time.Time
}

// maxSamplesPerRequest bounds the size of a single import request.
const maxSamplesPerRequest = 5000

// InsertMetricSamples writes samples with their own timestamps, batching many
// samples into each /api/v1/import/prometheus request.
func (v *VictoriaDB) InsertMetricSamples(samples []MetricSample) error {
	for start := 0; start < len(samples); start += maxSamplesPerRequest {
		end := start + maxSamplesPerRequest
		if end > len(samples) {
			end = len(samples)
		}

		var buf bytes.Buffer
		for _, s := range samples[start:end] {
			writePrometheusLine(&buf, s)
		}

		resp, err := v.Client.Post(v.MetricsURL+"/api/v1/import/prometheus", "text/plain", &buf)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return fmt.Errorf("victoria metrics write failed (%d): %s", resp.StatusCode, string(body))
		}
		resp.Body.Close()
	}
	return nil
}

// labelEscaper escapes backslashes and double-quotes inside label values.
var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// writePrometheusLine writes one sample in Prometheus exposition format:
// metric_name{label1="val1",label2="val2"} value timestamp_ms
func writePrometheusLine(buf *bytes.Buffer, s MetricSample) {
	buf.WriteString(s.Name)
	if len(s.Labels) > 0 {
		keys := make([]string, 0, len(s.Labels))
		for k := range s.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			fmt.Fprintf(buf, `%s="%s"`, k, labelEscaper.Replace(s.Labels[k]))
		}
		buf.WriteByte('}')
	}
	fmt.Fprintf(buf, " %s %d\n", strconv.FormatFloat(s.Value, 'f', -1, 64), s.Time.UnixMilli())
}

func (v *VictoriaDB) QueryMetrics(query string) (string, error) {
	u, err := url.Parse(v.MetricsURL + "/api/v1/query")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("query", query)
	// step=4200 extends the lookback window to 70 minutes so metrics written
	// every 5 minutes (CPU/memory) and SRUM data written hourly are both
	// always found between collection cycles.
	q.Set("step", "4200")
	u.RawQuery = q.Encode()

	resp, err := v.Client.Get(u.String())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("victoria metrics query failed (%d): %s", resp.StatusCode, string(body))
	}

	var result struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string `json:"metric"`
				Value  []interface{}     `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	// Format results in a clean, LLM-readable way
	var out bytes.Buffer
	for _, res := range result.Data.Result {
		// Extract the numeric value (index 1 of the [timestamp, value] pair)
		val := ""
		if len(res.Value) >= 2 {
			val = fmt.Sprintf("%v", res.Value[1])
		}

		// Build a label description; omit __name__ since we print query context elsewhere
		var labelParts []string
		for k, v := range res.Metric {
			if k != "__name__" {
				labelParts = append(labelParts, fmt.Sprintf("%s=%q", k, v))
			}
		}
		name := res.Metric["__name__"]
		if name == "" {
			name = "result"
		}
		if len(labelParts) > 0 {
			fmt.Fprintf(&out, "%s{%s}: %s\n", name, strings.Join(labelParts, ", "), val)
		} else {
			fmt.Fprintf(&out, "%s: %s\n", name, val)
		}
	}

	return out.String(), nil
}

// logsInsertPath is the VictoriaLogs JSON-lines endpoint. The parameters make
// VictoriaLogs store LogEntry.EventMessage as _msg and parse LogEntry.Timestamp
// as _time (both fields are consumed, so they no longer appear under their
// original names). Without them _msg holds a "missing _msg field" placeholder
// and _time is the ingestion time.
const logsInsertPath = "/insert/jsonline?_msg_field=eventMessage&_time_field=timestamp"

// logTimeLayouts are the timestamp formats the collectors produce: `log show
// --style json` on macOS, and RFC 3339 (with 7 fractional digits) from the
// Windows event log.
var logTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999-0700",
	time.RFC3339Nano,
}

// normalizeLogTimestamp converts a collector timestamp to RFC 3339. VictoriaLogs
// drops a line whose _time field it cannot parse, so an unrecognized value is
// cleared instead, which makes VictoriaLogs use the ingestion time.
func normalizeLogTimestamp(ts string) string {
	for _, layout := range logTimeLayouts {
		if t, err := time.Parse(layout, ts); err == nil {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}

// InsertLog inserts a log entry into VictoriaLogs.
func (v *VictoriaDB) InsertLog(entry LogEntry) error {
	entry.Timestamp = normalizeLogTimestamp(entry.Timestamp)
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	resp, err := v.Client.Post(v.LogsURL+logsInsertPath, "application/json", bytes.NewBuffer(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("victoria logs write failed (%d): %s", resp.StatusCode, string(body))
	}

	return nil
}

// InsertLogs inserts multiple log entries into VictoriaLogs in a single batch.
func (v *VictoriaDB) InsertLogs(entries []LogEntry) error {
	var buf bytes.Buffer
	for _, entry := range entries {
		entry.Timestamp = normalizeLogTimestamp(entry.Timestamp)
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}

	if buf.Len() == 0 {
		return nil
	}

	resp, err := v.Client.Post(v.LogsURL+logsInsertPath, "application/json", &buf)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("victoria logs batch write failed (%d): %s", resp.StatusCode, string(body))
	}

	return nil
}

func (v *VictoriaDB) QueryLogs(query string) (string, error) {
	u, err := url.Parse(v.LogsURL + "/select/logsql/query")
	if err != nil {
		return "", err
	}
	q := u.Query()

	// Default to the last 24h. Passing it as the start parameter instead of
	// editing the query keeps any LogsQL valid (top-level OR, "| pipes").
	// A query with its own _time: filter is left to that filter.
	if query == "" {
		query = "*"
	}
	if !strings.Contains(query, "_time:") {
		q.Set("start", time.Now().Add(-24*time.Hour).UTC().Format(time.RFC3339))
	}

	q.Set("query", query)
	u.RawQuery = q.Encode()

	resp, err := v.Client.Get(u.String())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("victoria logs query failed (%d): %s", resp.StatusCode, string(body))
	}

	// VictoriaLogs returns NDJSON. We'll read it line by line and format for LLM.
	var out bytes.Buffer
	decoder := json.NewDecoder(resp.Body)
	for {
		var logEntry map[string]interface{}
		if err := decoder.Decode(&logEntry); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}

		// Format entry for LLM context
		entryStr, _ := json.Marshal(logEntry)
		out.Write(entryStr)
		out.WriteByte('\n')
	}

	return out.String(), nil
}
