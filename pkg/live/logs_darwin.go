//go:build darwin

package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// QueryLogs reads the macOS unified log with `log show`, which keeps its own
// history (how far back depends on volume and level), so nothing is stored.
func QueryLogs(ctx context.Context, q LogQuery) (*LogResult, error) {
	if err := q.Validate(time.Now()); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, q.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/usr/bin/log", logShowArgs(q)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("run log show: %w", err)
	}
	c := newCollector(&q)
	parseErr := parseLogShow(stdout, c.add)
	waitErr := cmd.Wait()

	res := &LogResult{
		Source:  "macOS unified log (log show)",
		Start:   q.Start.Format(time.RFC3339),
		End:     q.End.Format(time.RFC3339),
		Filter:  BuildPredicate(q),
		Matched: c.matched,
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.Truncated = true
		res.Note = timeoutNote(q)
	case parseErr != nil:
		return nil, parseErr
	case waitErr != nil:
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("log show: %v: %s", waitErr, msg)
		}
		return nil, fmt.Errorf("log show: %w", waitErr)
	}
	if q.StatsBy != "" {
		res.Stats = c.stats()
	} else {
		res.Entries = c.newestFirst()
		res.Truncated = res.Truncated || c.matched > len(res.Entries)
	}
	return res, nil
}
