// Package collector records, every collect_interval, the data the OS does not
// keep history for (CPU, memory, per-process usage, network, volumes, SRUM on
// Windows, folder scans) into the SQLite history store. Logs are not
// collected: the OS keeps them, and pkg/live reads them on demand.
package collector

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"stethos/pkg/db"
	"stethos/pkg/live"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

// processMinRSS filters process samples to reduce noise: processes using less
// memory are recorded only if they used at least processMinCPU.
const (
	processMinRSS = 50 << 20 // 50 MB
	processMinCPU = 1.0      // percent of one core
)

// cpuTracker measures per-process CPU use between collections, so
// process_cpu_pct is the average over the interval, not since process start.
var cpuTracker live.CPUTracker

// CollectMetrics records one sample of every interval metric.
func CollectMetrics(database *db.Store) error {
	steps := []struct {
		name string
		fn   func(*db.Store) error
	}{
		{"system", collectSystemMetrics},
		{"process", collectProcessMetrics},
		{"network", collectNetworkMetrics},
		{"disk", collectDiskUsage},
	}
	steps = append(steps, platformCollectors...)
	for _, s := range steps {
		if err := s.fn(database); err != nil {
			fmt.Printf("failed to collect %s metrics: %v\n", s.name, err)
		}
	}
	return nil
}

func collectSystemMetrics(database *db.Store) error {
	now := time.Now()
	host := map[string]string{"host": "localhost"}
	var samples []db.MetricSample
	if pct, err := cpu.Percent(time.Second, false); err == nil && len(pct) > 0 {
		samples = append(samples, db.MetricSample{Name: "cpu_usage_pct", Value: pct[0], Labels: host, Time: now})
	}
	v, err := mem.VirtualMemory()
	if err != nil {
		return err
	}
	samples = append(samples,
		db.MetricSample{Name: "memory_used_mb", Value: float64(v.Used) / (1 << 20), Labels: host, Time: now},
		db.MetricSample{Name: "memory_free_mb", Value: float64(v.Available) / (1 << 20), Labels: host, Time: now},
	)
	if sw, err := mem.SwapMemory(); err == nil {
		samples = append(samples, db.MetricSample{Name: "swap_used_mb", Value: float64(sw.Used) / (1 << 20), Labels: host, Time: now})
	}
	return database.InsertMetricSamples(samples)
}

func collectProcessMetrics(database *db.Store) error {
	procs, err := cpuTracker.Measure(context.Background())
	if err != nil {
		return err
	}
	now := time.Now()
	var samples []db.MetricSample
	for _, s := range procs {
		m, err := s.Proc.MemoryInfo()
		if err != nil {
			continue
		}
		if m.RSS < processMinRSS && s.CPUPct < processMinCPU {
			continue
		}
		name, err := s.Proc.Name()
		if err != nil || name == "" {
			name = "unknown"
		}
		labels := map[string]string{"pid": strconv.Itoa(int(s.Proc.Pid)), "process_name": filepath.Base(name)}
		samples = append(samples, db.MetricSample{Name: "process_memory_mb", Value: float64(m.RSS) / (1 << 20), Labels: labels, Time: now})
		if s.CPUPct >= 0 { // unknown on the first run and for new processes
			samples = append(samples, db.MetricSample{Name: "process_cpu_pct", Value: s.CPUPct, Labels: labels, Time: now})
		}
	}
	return database.InsertMetricSamples(samples)
}

func collectNetworkMetrics(database *db.Store) error {
	counters, err := net.IOCounters(true)
	if err != nil {
		return err
	}
	now := time.Now()
	var samples []db.MetricSample
	for _, c := range counters {
		if !live.UsefulInterface(c) {
			continue
		}
		labels := map[string]string{"interface": c.Name}
		samples = append(samples,
			db.MetricSample{Name: "network_bytes_sent_total", Value: float64(c.BytesSent), Labels: labels, Time: now},
			db.MetricSample{Name: "network_bytes_received_total", Value: float64(c.BytesRecv), Labels: labels, Time: now},
		)
	}
	return database.InsertMetricSamples(samples)
}

// collectDiskUsage records size, used and free space for each mounted volume.
func collectDiskUsage(database *db.Store) error {
	vols, err := live.Volumes(context.Background())
	if err != nil {
		return err
	}
	now := time.Now()
	var samples []db.MetricSample
	for _, v := range vols {
		labels := map[string]string{"mountpoint": v.Mountpoint, "device": v.Device, "fstype": v.FSType}
		samples = append(samples,
			db.MetricSample{Name: "disk_total_bytes", Value: float64(v.TotalBytes), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_used_bytes", Value: float64(v.UsedBytes), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_free_bytes", Value: float64(v.FreeBytes), Labels: labels, Time: now},
			db.MetricSample{Name: "disk_used_pct", Value: v.UsedPct, Labels: labels, Time: now},
		)
	}
	return database.InsertMetricSamples(samples)
}
