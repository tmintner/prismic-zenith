// Package db stores the metric history Stethos records (the data the OS does
// not keep itself) in a local SQLite file, and runs read-only SQL over it.
//
// Schema:
//
//	series(id, name, labels)        one row per metric name + label set; labels is a JSON object
//	samples(series_id, ts, value)   ts is unix seconds
//	metrics                         view joining both, with the common labels as columns
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// MetricSample is one metric value at a specific point in time.
type MetricSample struct {
	Name   string
	Value  float64
	Labels map[string]string
	Time   time.Time
}

// Store is the SQLite metric history.
type Store struct {
	path string
	w    *sql.DB // single writer connection
	r    *sql.DB // read-only connections for queries

	mu     sync.Mutex
	series map[string]int64 // name + "\x00" + labels JSON → series id
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS series (
	id     INTEGER PRIMARY KEY,
	name   TEXT NOT NULL,
	labels TEXT NOT NULL DEFAULT '{}',
	UNIQUE (name, labels)
);
CREATE TABLE IF NOT EXISTS samples (
	series_id INTEGER NOT NULL,
	ts        INTEGER NOT NULL,
	value     REAL NOT NULL,
	PRIMARY KEY (series_id, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS samples_ts ON samples (ts);
DROP VIEW IF EXISTS metrics;
CREATE VIEW metrics AS
SELECT
	s.name AS name,
	m.ts AS ts,
	strftime('%Y-%m-%d %H:%M:%S', m.ts, 'unixepoch', 'localtime') AS time,
	m.value AS value,
	s.labels AS labels,
	json_extract(s.labels, '$.process_name') AS process_name,
	CAST(json_extract(s.labels, '$.pid') AS INTEGER) AS pid,
	json_extract(s.labels, '$.app_name') AS app_name,
	json_extract(s.labels, '$.user_name') AS user_name,
	json_extract(s.labels, '$.source') AS source,
	json_extract(s.labels, '$.interface') AS interface,
	json_extract(s.labels, '$.mountpoint') AS mountpoint,
	json_extract(s.labels, '$.path') AS path,
	json_extract(s.labels, '$.category') AS category,
	json_extract(s.labels, '$.root') AS root
FROM samples m JOIN series s ON s.id = m.series_id;
`

// Open creates or opens the history database at path.
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	w, err := sql.Open("sqlite", "file:"+abs+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if _, err := w.Exec(schemaSQL); err != nil {
		w.Close()
		return nil, fmt.Errorf("create history schema: %w", err)
	}
	// query_only and mode=ro make these connections unable to write, whatever
	// SQL they are given.
	r, err := sql.Open("sqlite", "file:"+abs+"?mode=ro&_pragma=busy_timeout(10000)&_pragma=query_only(1)")
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	return &Store{path: abs, w: w, r: r, series: map[string]int64{}}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	return errors.Join(s.r.Close(), s.w.Close())
}

// Path is the database file.
func (s *Store) Path() string { return s.path }

// InsertMetric records one value stamped now.
func (s *Store) InsertMetric(name string, value float64, labels map[string]string) error {
	return s.InsertMetricSamples([]MetricSample{{Name: name, Value: value, Labels: labels, Time: time.Now()}})
}

// InsertMetricSamples records samples with their own timestamps in one
// transaction. A sample for a series and second that already exists replaces it.
func (s *Store) InsertMetricSamples(samples []MetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ins, err := tx.Prepare(`INSERT OR REPLACE INTO samples (series_id, ts, value) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()

	added := map[string]int64{} // new series, cached only after commit
	for _, smp := range samples {
		labels := "{}"
		if len(smp.Labels) > 0 {
			b, err := json.Marshal(smp.Labels) // map keys are sorted: canonical
			if err != nil {
				return err
			}
			labels = string(b)
		}
		key := smp.Name + "\x00" + labels
		id, ok := s.series[key]
		if !ok {
			id, ok = added[key]
		}
		if !ok {
			if err := tx.QueryRow(`INSERT INTO series (name, labels) VALUES (?, ?)
				ON CONFLICT (name, labels) DO UPDATE SET name = excluded.name RETURNING id`, smp.Name, labels).Scan(&id); err != nil {
				return fmt.Errorf("series %s: %w", smp.Name, err)
			}
			added[key] = id
		}
		if _, err := ins.Exec(id, smp.Time.Unix(), smp.Value); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for k, v := range added {
		s.series[k] = v
	}
	return nil
}

// Prune deletes samples older than before and series left without samples.
func (s *Store) Prune(before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.w.Exec(`DELETE FROM samples WHERE ts < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.w.Exec(`DELETE FROM series WHERE id NOT IN (SELECT DISTINCT series_id FROM samples)`); err != nil {
		return n, err
	}
	s.series = map[string]int64{} // ids of deleted series must not be reused
	return n, nil
}

// QueryResult is the outcome of a read-only query.
type QueryResult struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Truncated bool     `json:"truncated,omitempty"`
}

var (
	readStmtRE = regexp.MustCompile(`(?is)^\s*(select|with)\b`)
	attachRE   = regexp.MustCompile(`(?i)\b(attach|detach|pragma|vacuum)\b`)
)

// ErrBadQuery wraps errors caused by the query text rather than the database.
var ErrBadQuery = errors.New("bad query")

// CheckReadQuery reports whether q is a single SELECT/WITH statement.
func CheckReadQuery(q string) error {
	q = strings.TrimSpace(q)
	q = strings.TrimSpace(strings.TrimSuffix(q, ";"))
	switch {
	case q == "":
		return fmt.Errorf("%w: empty query", ErrBadQuery)
	case !readStmtRE.MatchString(q):
		return fmt.Errorf("%w: only SELECT or WITH queries are allowed", ErrBadQuery)
	case strings.Contains(q, ";"):
		return fmt.Errorf("%w: only one statement is allowed", ErrBadQuery)
	case attachRE.MatchString(q):
		return fmt.Errorf("%w: ATTACH, DETACH, PRAGMA and VACUUM are not allowed", ErrBadQuery)
	}
	return nil
}

// Query runs one read-only SELECT and returns at most maxRows rows.
func (s *Store) Query(ctx context.Context, q string, maxRows int) (*QueryResult, error) {
	if err := CheckReadQuery(q); err != nil {
		return nil, err
	}
	q = strings.TrimSuffix(strings.TrimSpace(q), ";")
	rows, err := s.r.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadQuery, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	res := &QueryResult{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadQuery, err)
	}
	return res, nil
}

// QueryText runs a read-only query and formats the result as tab-separated
// text with a header line, for LLM prompts.
func (s *Store) QueryText(ctx context.Context, q string, maxRows int) (string, error) {
	res, err := s.Query(ctx, q, maxRows)
	if err != nil {
		return "", err
	}
	if len(res.Rows) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString(strings.Join(res.Columns, "\t"))
	b.WriteByte('\n')
	for _, row := range res.Rows {
		for i, v := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			if v == nil {
				b.WriteString("NULL")
			} else {
				fmt.Fprint(&b, v)
			}
		}
		b.WriteByte('\n')
	}
	if res.Truncated {
		fmt.Fprintf(&b, "(truncated at %d rows)\n", maxRows)
	}
	return b.String(), nil
}

// NameInfo summarizes one recorded metric.
type NameInfo struct {
	Name    string `json:"name"`
	Series  int64  `json:"series"`
	Samples int64  `json:"samples"`
	First   string `json:"first"`
	Last    string `json:"last"`
}

// Names lists the metrics that have samples, with their time range.
func (s *Store) Names(ctx context.Context) ([]NameInfo, error) {
	rows, err := s.r.QueryContext(ctx, `
		SELECT s.name, COUNT(DISTINCT s.id), COUNT(*),
			strftime('%Y-%m-%d %H:%M:%S', MIN(m.ts), 'unixepoch', 'localtime'),
			strftime('%Y-%m-%d %H:%M:%S', MAX(m.ts), 'unixepoch', 'localtime')
		FROM samples m JOIN series s ON s.id = m.series_id
		GROUP BY s.name ORDER BY s.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NameInfo{}
	for rows.Next() {
		var n NameInfo
		if err := rows.Scan(&n.Name, &n.Series, &n.Samples, &n.First, &n.Last); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
