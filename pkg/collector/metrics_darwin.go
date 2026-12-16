//go:build darwin

package collector

import "stethos/pkg/db"

// platformCollectors are the macOS-only interval collectors (none).
var platformCollectors []struct {
	name string
	fn   func(*db.Store) error
}

// CollectSrumHistoricalMetrics is a no-op on non-Windows platforms.
// SRUM is a Windows-only data source.
func CollectSrumHistoricalMetrics(database *db.Store) error {
	return nil
}

// ProbeSrumRegistry is a no-op on non-Windows platforms.
func ProbeSrumRegistry() error {
	return nil
}
