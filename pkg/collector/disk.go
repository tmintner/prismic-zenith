package collector

import (
	"fmt"
	"strings"
	"time"

	"zenith/pkg/db"

	"github.com/shirou/gopsutil/v4/disk"
)

// skippedFSTypes are pseudo or virtual filesystems with no meaningful usage.
var skippedFSTypes = map[string]bool{
	"devfs": true, "autofs": true, "nullfs": true, "lifs": true, "fdesc": true,
}

// includeVolume reports whether a mounted volume is worth recording. On macOS
// the APFS helper volumes under /System/Volumes (VM, Preboot, Update, ...)
// share space with the Data volume and only add noise, so only Data is kept.
func includeVolume(p disk.PartitionStat) bool {
	if skippedFSTypes[strings.ToLower(p.Fstype)] {
		return false
	}
	if strings.HasPrefix(p.Mountpoint, "/System/Volumes/") && p.Mountpoint != "/System/Volumes/Data" {
		return false
	}
	return true
}

// collectDiskUsage records size, used and free space for each mounted volume.
func collectDiskUsage(database *db.VictoriaDB) error {
	parts, err := disk.Partitions(false)
	if err != nil {
		return fmt.Errorf("list partitions: %w", err)
	}
	now := time.Now()
	var samples []db.MetricSample
	seen := map[string]bool{}
	for _, p := range parts {
		if !includeVolume(p) || seen[p.Mountpoint] {
			continue
		}
		seen[p.Mountpoint] = true
		u, err := disk.Usage(p.Mountpoint)
		if err != nil || u.Total == 0 {
			continue
		}
		labels := map[string]string{"mountpoint": p.Mountpoint, "device": p.Device, "fstype": p.Fstype}
		samples = append(samples,
			db.MetricSample{Name: "disk_total_bytes", Value: float64(u.Total), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_used_bytes", Value: float64(u.Used), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_free_bytes", Value: float64(u.Free), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_used_pct", Value: u.UsedPercent, Labels: labels, Time: now},
		)
	}
	if len(samples) == 0 {
		return nil
	}
	return database.InsertMetricSamples(samples)
}
