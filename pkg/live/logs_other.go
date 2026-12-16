//go:build !darwin && !windows

package live

import (
	"context"
	"fmt"
	"runtime"
)

// QueryLogs is only implemented on macOS and Windows.
func QueryLogs(ctx context.Context, q LogQuery) (*LogResult, error) {
	return nil, fmt.Errorf("live logs are not supported on %s", runtime.GOOS)
}
