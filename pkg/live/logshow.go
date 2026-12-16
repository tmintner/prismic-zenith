package live

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

// logShowEntry is one line of `log show --style ndjson`.
type logShowEntry struct {
	Timestamp    string `json:"timestamp"`
	ProcessID    int    `json:"processID"`
	ProcessPath  string `json:"processImagePath"`
	Subsystem    string `json:"subsystem"`
	Category     string `json:"category"`
	MessageType  string `json:"messageType"` // Default, Info, Debug, Error, Fault
	EventMessage string `json:"eventMessage"`
	EventType    string `json:"eventType"`
	Finished     *int   `json:"finished"` // set only on the closing summary line
}

// logShowTime is the timestamp layout of `log show --style ndjson`.
const logShowTime = "2006-01-02 15:04:05.999999999-0700"

// parseLogShow reads `log show --style ndjson` output line by line, so memory
// stays flat however much the window holds, and calls add for each entry.
// Invalid lines and the closing {"count":N,"finished":1} summary are skipped.
func parseLogShow(r io.Reader, add func(LogEntry)) error {
	br := bufio.NewReaderSize(r, 256<<10)
	for {
		line, readErr := br.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var raw logShowEntry
			if err := json.Unmarshal(line, &raw); err == nil && !(raw.Finished != nil && raw.EventType == "") {
				ts := raw.Timestamp
				if t, err := time.Parse(logShowTime, ts); err == nil {
					ts = t.Format("2006-01-02T15:04:05.000Z07:00")
				}
				add(LogEntry{
					Time:      ts,
					Process:   filepath.Base(raw.ProcessPath),
					PID:       raw.ProcessID,
					Subsystem: raw.Subsystem,
					Category:  raw.Category,
					Level:     strings.ToLower(raw.MessageType),
					Message:   raw.EventMessage,
				})
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// predicateString quotes s for a `log show` predicate.
func predicateString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// BuildPredicate turns the query filters into a `log show --predicate`
// expression ("" when there are none).
func BuildPredicate(q LogQuery) string {
	var parts []string
	switch q.Level {
	case "error", "warning":
		parts = append(parts, "(messageType == error OR messageType == fault)")
	case "fault", "info", "debug", "default":
		parts = append(parts, "messageType == "+q.Level)
	}
	if q.Process != "" {
		parts = append(parts, "process ==[c] "+predicateString(q.Process))
	}
	if q.Subsystem != "" {
		parts = append(parts, "subsystem CONTAINS[c] "+predicateString(q.Subsystem))
	}
	if q.Category != "" {
		parts = append(parts, "category ==[c] "+predicateString(q.Category))
	}
	if q.Contains != "" {
		parts = append(parts, "eventMessage CONTAINS[c] "+predicateString(q.Contains))
	}
	if p := strings.TrimSpace(q.Predicate); p != "" {
		parts = append(parts, "("+p+")")
	}
	return strings.Join(parts, " AND ")
}

// logShowArgs builds the `log show` arguments for q (already validated).
func logShowArgs(q LogQuery) []string {
	const layout = "2006-01-02 15:04:05"
	args := []string{"show", "--style", "ndjson",
		"--start", q.Start.Local().Format(layout),
		"--end", q.End.Local().Format(layout)}
	switch q.Level {
	case "info":
		args = append(args, "--info")
	case "debug":
		args = append(args, "--info", "--debug")
	}
	if p := BuildPredicate(q); p != "" {
		args = append(args, "--predicate", p)
	}
	return args
}

func timeoutNote(q LogQuery) string {
	return fmt.Sprintf("log show did not finish within %s, so only the oldest part of the window was read; narrow the time window or add filters (level, process, contains)", q.Timeout)
}
