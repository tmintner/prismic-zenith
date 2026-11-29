package collector

// Platform-independent SRUM (System Resource Usage Monitor) helpers. The
// Windows collector reads SRUDB.dat with go-ese and hands rows to these
// functions, which keeps the decoding logic testable on any OS.

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf16"

	"zenith/pkg/db"

	"github.com/Velocidex/ordereddict"
)

// SRUM SruDbIdMapTable IdType values.
const (
	srumIdTypeApp     = 0 // application path
	srumIdTypeService = 1 // service name
	srumIdTypePackage = 2 // UWP package name
	srumIdTypeUserSID = 3 // binary user SID
)

// srumSourceLabel marks samples that came from SRUDB.dat, so queries can tell
// them apart from the live per-process counters that share the metric names.
const srumSourceLabel = "srum"

// srumIdEntry is one decoded row of SruDbIdMapTable.
type srumIdEntry struct {
	ID     int32
	IsUser bool
	Value  string // app path / service / package name, or SID string for users
}

// parseSrumIdMapRow decodes a SruDbIdMapTable row. ok is false for rows that
// should be skipped.
func parseSrumIdMapRow(row *ordereddict.Dict) (entry srumIdEntry, ok bool) {
	id, ok := dictInt64(row, "IdIndex")
	if !ok {
		id, ok = dictInt64(row, "Id")
	}
	if !ok {
		return entry, false
	}
	idType, _ := dictInt64(row, "IdType")

	raw, ok := row.Get("IdBlob")
	if !ok {
		raw, ok = row.Get("Value")
	}
	if !ok {
		return entry, false
	}
	blob, ok := raw.(string)
	if !ok || blob == "" {
		return entry, false
	}

	entry.ID = int32(id)
	if idType == srumIdTypeUserSID {
		b, err := hex.DecodeString(blob)
		if err != nil {
			return entry, false
		}
		sid, ok := parseBinarySID(b)
		if !ok {
			return entry, false
		}
		entry.IsUser = true
		entry.Value = sid
		return entry, true
	}

	// App paths, service names and package names are UTF-16LE strings.
	entry.Value = sanitizeAppName(decodeUTF16HexString(blob))
	return entry, entry.Value != ""
}

// parseBinarySID converts a binary Windows SID to its "S-1-5-21-..." form.
func parseBinarySID(b []byte) (string, bool) {
	if len(b) < 8 || b[0] != 1 {
		return "", false
	}
	subCount := int(b[1])
	if len(b) != 8+4*subCount {
		return "", false
	}
	var authority uint64
	for _, x := range b[2:8] {
		authority = authority<<8 | uint64(x)
	}
	var sb strings.Builder
	if authority < 1<<32 {
		fmt.Fprintf(&sb, "S-1-%d", authority)
	} else {
		fmt.Fprintf(&sb, "S-1-0x%012X", authority)
	}
	for i := 0; i < subCount; i++ {
		fmt.Fprintf(&sb, "-%d", binary.LittleEndian.Uint32(b[8+4*i:]))
	}
	return sb.String(), true
}

// srumUsage is one row of the Application Resource Usage table, resolved to
// names.
type srumUsage struct {
	App          string
	User         string
	Time         time.Time
	FgCycleTime  int64
	BgCycleTime  int64
	BytesRead    int64
	BytesWritten int64
}

// parseSrumUsageRow reads the counters from an Application Resource Usage
// ({D10CA2FE-...}) row. SRUM splits every counter into foreground and
// background columns; the totals are their sums.
func parseSrumUsageRow(row *ordereddict.Dict) (u srumUsage, ok bool) {
	ts, ok := row.Get("TimeStamp")
	if !ok {
		return u, false
	}
	t, ok := ts.(time.Time)
	if !ok || t.IsZero() {
		return u, false
	}
	u.Time = t

	u.FgCycleTime, _ = dictInt64(row, "ForegroundCycleTime")
	u.BgCycleTime, _ = dictInt64(row, "BackgroundCycleTime")
	fgRead, _ := dictInt64(row, "ForegroundBytesRead")
	bgRead, _ := dictInt64(row, "BackgroundBytesRead")
	fgWritten, _ := dictInt64(row, "ForegroundBytesWritten")
	bgWritten, _ := dictInt64(row, "BackgroundBytesWritten")
	u.BytesRead = fgRead + bgRead
	u.BytesWritten = fgWritten + bgWritten
	return u, true
}

// buildSrumSamples turns usage rows into metric samples stamped with each
// row's own SRUM time. Rows that resolve to the same app, user and time are
// summed, since VictoriaMetrics keeps only one sample per series and time.
func buildSrumSamples(rows []srumUsage) []db.MetricSample {
	type key struct {
		app, user string
		t         int64
	}
	sums := make(map[key]*srumUsage)
	var order []key
	for _, r := range rows {
		k := key{r.App, r.User, r.Time.UnixMilli()}
		s, exists := sums[k]
		if !exists {
			c := r
			sums[k] = &c
			order = append(order, k)
			continue
		}
		s.FgCycleTime += r.FgCycleTime
		s.BgCycleTime += r.BgCycleTime
		s.BytesRead += r.BytesRead
		s.BytesWritten += r.BytesWritten
	}

	samples := make([]db.MetricSample, 0, len(order)*5)
	for _, k := range order {
		r := sums[k]
		labels := map[string]string{
			"app_name":  r.App,
			"user_name": r.User,
			"source":    srumSourceLabel,
		}
		add := func(name string, v int64) {
			samples = append(samples, db.MetricSample{Name: name, Value: float64(v), Labels: labels, Time: r.Time})
		}
		add("srum_app_cycle_time_total", r.FgCycleTime+r.BgCycleTime)
		add("srum_app_foreground_cycle_time_total", r.FgCycleTime)
		add("srum_app_background_cycle_time_total", r.BgCycleTime)
		add("srum_app_bytes_read_total", r.BytesRead)
		add("srum_app_bytes_written_total", r.BytesWritten)
	}
	return samples
}

// srumState remembers the newest SRUM row already ingested, so each run only
// adds new rows and restarts don't write duplicates. LastRead and
// LastFileModTime let a run skip the VSS copy when SRUDB.dat hasn't changed
// (see srumDbNeedsRead).
type srumState struct {
	LastTimestamp   time.Time `json:"last_timestamp"`
	LastRead        time.Time `json:"last_read,omitempty"`
	LastFileModTime time.Time `json:"last_file_mod_time,omitempty"`
}

const srumStateFile = "zenith_srum_state.json"

func loadSrumState(path string) srumState {
	var st srumState
	data, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	return st
}

func saveSrumState(path string, st srumState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// dictInt64 reads any integer type the ESE parser produces. 64-bit SRUM
// counters come back as uint64 and small columns such as IdType as uint8 or
// int16, so all of them must be accepted.
func dictInt64(m *ordereddict.Dict, key string) (int64, bool) {
	v, ok := m.Get(key)
	if !ok {
		return 0, false
	}
	switch t := v.(type) {
	case int:
		return int64(t), true
	case int8:
		return int64(t), true
	case int16:
		return int64(t), true
	case int32:
		return int64(t), true
	case int64:
		return t, true
	case uint8:
		return int64(t), true
	case uint16:
		return int64(t), true
	case uint32:
		return int64(t), true
	case uint64:
		return int64(t), true
	default:
		return 0, false
	}
}

// decodeUTF16HexString converts a hex-encoded UTF-16LE string (as returned by
// go-ese for Long Binary columns in SRUDB.dat) to a regular UTF-8 Go string.
// If the input is not valid hex or UTF-16LE, the raw input is returned as-is.
func decodeUTF16HexString(s string) string {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) < 2 {
		return s // not hex-encoded, return raw
	}
	u16 := make([]uint16, len(b)/2)
	for i := range u16 {
		u16[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	for len(u16) > 0 && u16[len(u16)-1] == 0 {
		u16 = u16[:len(u16)-1]
	}
	if len(u16) == 0 {
		return s
	}
	return string(utf16.Decode(u16))
}

// sanitizeAppName cleans up an app name decoded from SRUM, stripping null bytes
// and normalising device paths to use forward slashes so they are safe as
// VictoriaMetrics label values. Returns "" for obviously corrupted entries.
func sanitizeAppName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\x00", ""))
	if name == "" {
		return ""
	}
	for _, r := range name {
		if r < 0x20 && r != 0x09 { // control chars except tab
			return ""
		}
	}
	if strings.HasPrefix(name, `\`) {
		name = strings.ReplaceAll(name, `\`, "/")
	}
	// Reject truncated device paths such as "/Device/" or "/Device/Har".
	if strings.HasPrefix(name, "/Device/") && len(name) < 20 {
		return ""
	}
	return name
}
