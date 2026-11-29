package collector

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"zenith/pkg/db"
)

// logBatchSize is how many log entries are sent to VictoriaLogs per request.
// Streaming in batches keeps memory flat however many entries `log show`
// returns; reading its whole output at once cost about 200 MB per 5 minutes of
// logs, and Go kept that memory after a busy interval.
const logBatchSize = 2000

// LogShowEntry is one line of `log show --style ndjson`.
type LogShowEntry struct {
	Timestamp    string `json:"timestamp"`
	ProcessID    int    `json:"processID"`
	ProcessName  string `json:"processImagePath"`
	Subsystem    string `json:"subsystem"`
	Category     string `json:"category"`
	LogLevel     string `json:"messageType"` // Default, Info, Debug, Error, Fault
	EventMessage string `json:"eventMessage"`
	EventType    string `json:"eventType"`
	Finished     *int   `json:"finished"` // set only on the closing summary line
}

// streamLogShow reads `log show --style ndjson` output line by line and calls
// insert with batches of at most batchSize entries. The batch slice is reused,
// so insert must not keep it. Lines that aren't valid JSON and the closing
// {"count":N,"finished":1} summary are skipped. It returns the number of
// entries passed to insert.
func streamLogShow(r io.Reader, batchSize int, insert func([]db.LogEntry) error) (int, error) {
	if batchSize <= 0 {
		batchSize = logBatchSize
	}
	br := bufio.NewReaderSize(r, 256<<10)
	batch := make([]db.LogEntry, 0, batchSize)
	sent := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := insert(batch); err != nil {
			return err
		}
		sent += len(batch)
		clear(batch) // drop string references before reuse
		batch = batch[:0]
		return nil
	}

	for {
		line, readErr := br.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var raw LogShowEntry
			if err := json.Unmarshal(line, &raw); err == nil && !(raw.Finished != nil && raw.EventType == "") {
				batch = append(batch, db.LogEntry{
					Timestamp:    raw.Timestamp,
					ProcessID:    raw.ProcessID,
					ProcessName:  raw.ProcessName,
					Subsystem:    raw.Subsystem,
					Category:     raw.Category,
					LogLevel:     raw.LogLevel,
					EventMessage: raw.EventMessage,
				})
				if len(batch) >= batchSize {
					if err := flush(); err != nil {
						return sent, err
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return sent, readErr
		}
	}
	return sent, flush()
}
