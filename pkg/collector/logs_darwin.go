//go:build darwin

package collector

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"zenith/pkg/db"
)

// CollectLogs sends the last duration of macOS logs to VictoriaLogs. It
// streams `log show --style ndjson` in batches (see streamLogShow) instead of
// reading the whole output into memory.
func CollectLogs(database *db.VictoriaDB, duration string) error {
	dur, err := time.ParseDuration(duration)
	if err != nil {
		dur = 5 * time.Minute
	}
	lastArg := fmt.Sprintf("%ds", int(dur.Seconds()))

	cmd := exec.Command("log", "show", "--last", lastArg, "--style", "ndjson")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to run log show: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to run log show: %v", err)
	}

	_, streamErr := streamLogShow(stdout, logBatchSize, database.InsertLogs)
	if streamErr != nil {
		// Stop log show so Wait doesn't block on a full pipe.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("failed to insert logs: %v", streamErr)
	}
	if err := cmd.Wait(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("failed to run log show: %v: %s", err, msg)
		}
		return fmt.Errorf("failed to run log show: %v", err)
	}
	return nil
}
