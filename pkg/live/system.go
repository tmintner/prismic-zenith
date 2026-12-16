// Package live reads the machine's current state straight from the OS: CPU,
// memory, volumes, network, processes, and the OS's own logs (macOS unified
// log, Windows Event Log). Nothing here is stored; answers are as of the call.
package live

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

// System is a snapshot of system-wide usage.
type System struct {
	Time          string      `json:"time"`
	SampleSeconds float64     `json:"sample_seconds"`
	Hostname      string      `json:"hostname"`
	OS            string      `json:"os"`
	Platform      string      `json:"platform,omitempty"`
	Version       string      `json:"platform_version,omitempty"`
	BootTime      string      `json:"boot_time,omitempty"`
	UptimeHours   float64     `json:"uptime_hours,omitempty"`
	CPU           CPUInfo     `json:"cpu"`
	Memory        MemoryInfo  `json:"memory"`
	Volumes       []Volume    `json:"volumes"`
	Network       NetworkInfo `json:"network"`
	Errors        []string    `json:"errors,omitempty"`
}

type CPUInfo struct {
	UsagePct     float64 `json:"usage_pct"`
	LogicalCores int     `json:"logical_cores"`
	Load1        float64 `json:"load_1m,omitempty"`
	Load5        float64 `json:"load_5m,omitempty"`
	Load15       float64 `json:"load_15m,omitempty"`
}

type MemoryInfo struct {
	TotalMB     float64 `json:"total_mb"`
	UsedMB      float64 `json:"used_mb"`
	AvailableMB float64 `json:"available_mb"`
	UsedPct     float64 `json:"used_pct"`
	SwapTotalMB float64 `json:"swap_total_mb"`
	SwapUsedMB  float64 `json:"swap_used_mb"`
}

// Volume is one mounted volume's size and usage.
type Volume struct {
	Mountpoint string  `json:"mountpoint"`
	Device     string  `json:"device"`
	FSType     string  `json:"fstype"`
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	FreeBytes  uint64  `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

type NetworkInfo struct {
	SentBytesPerSec float64          `json:"sent_bytes_per_sec"`
	RecvBytesPerSec float64          `json:"recv_bytes_per_sec"`
	Interfaces      []InterfaceUsage `json:"interfaces"`
}

// InterfaceUsage is one network interface's throughput during the sample and
// its counters since boot.
type InterfaceUsage struct {
	Name            string  `json:"name"`
	SentBytesPerSec float64 `json:"sent_bytes_per_sec"`
	RecvBytesPerSec float64 `json:"recv_bytes_per_sec"`
	SentBytesTotal  uint64  `json:"sent_bytes_total"`
	RecvBytesTotal  uint64  `json:"recv_bytes_total"`
}

const mb = 1024 * 1024

// Snapshot measures system-wide usage. CPU and network rates are averaged
// over sample (one second if zero).
func Snapshot(ctx context.Context, sample time.Duration) (*System, error) {
	if sample <= 0 {
		sample = time.Second
	}
	s := &System{OS: runtime.GOOS, SampleSeconds: sample.Seconds()}
	s.Hostname, _ = os.Hostname()
	fail := func(what string, err error) { s.Errors = append(s.Errors, what+": "+err.Error()) }

	netBefore, netErr := net.IOCountersWithContext(ctx, true)
	start := time.Now()
	cpuPct, err := cpu.PercentWithContext(ctx, sample, false) // blocks for sample
	if err != nil {
		fail("cpu", err)
	} else if len(cpuPct) > 0 {
		s.CPU.UsagePct = round(cpuPct[0])
	}
	elapsed := time.Since(start).Seconds()
	s.Time = time.Now().Format(time.RFC3339)

	if netErr == nil {
		netAfter, err := net.IOCountersWithContext(ctx, true)
		if err != nil {
			fail("network", err)
		} else {
			s.Network = networkRates(netBefore, netAfter, elapsed)
		}
	} else {
		fail("network", netErr)
	}

	s.CPU.LogicalCores, _ = cpu.CountsWithContext(ctx, true)
	if runtime.GOOS != "windows" {
		if l, err := load.AvgWithContext(ctx); err == nil {
			s.CPU.Load1, s.CPU.Load5, s.CPU.Load15 = round(l.Load1), round(l.Load5), round(l.Load15)
		}
	}
	if v, err := mem.VirtualMemoryWithContext(ctx); err != nil {
		fail("memory", err)
	} else {
		s.Memory = MemoryInfo{
			TotalMB:     round(float64(v.Total) / mb),
			UsedMB:      round(float64(v.Used) / mb),
			AvailableMB: round(float64(v.Available) / mb),
			UsedPct:     round(v.UsedPercent),
		}
	}
	if sw, err := mem.SwapMemoryWithContext(ctx); err == nil {
		s.Memory.SwapTotalMB = round(float64(sw.Total) / mb)
		s.Memory.SwapUsedMB = round(float64(sw.Used) / mb)
	}
	if info, err := host.InfoWithContext(ctx); err == nil {
		s.Platform, s.Version = info.Platform, info.PlatformVersion
		if info.BootTime > 0 {
			s.BootTime = time.Unix(int64(info.BootTime), 0).Format(time.RFC3339)
			s.UptimeHours = round(float64(info.Uptime) / 3600)
		}
	}
	if vols, err := Volumes(ctx); err != nil {
		fail("volumes", err)
	} else {
		s.Volumes = vols
	}
	return s, nil
}

func networkRates(before, after []net.IOCountersStat, seconds float64) NetworkInfo {
	prev := map[string]net.IOCountersStat{}
	for _, c := range before {
		prev[c.Name] = c
	}
	out := NetworkInfo{Interfaces: []InterfaceUsage{}}
	for _, c := range after {
		if !UsefulInterface(c) {
			continue
		}
		u := InterfaceUsage{Name: c.Name, SentBytesTotal: c.BytesSent, RecvBytesTotal: c.BytesRecv}
		if p, ok := prev[c.Name]; ok && seconds > 0 && c.BytesSent >= p.BytesSent && c.BytesRecv >= p.BytesRecv {
			u.SentBytesPerSec = round(float64(c.BytesSent-p.BytesSent) / seconds)
			u.RecvBytesPerSec = round(float64(c.BytesRecv-p.BytesRecv) / seconds)
		}
		out.SentBytesPerSec += u.SentBytesPerSec
		out.RecvBytesPerSec += u.RecvBytesPerSec
		out.Interfaces = append(out.Interfaces, u)
	}
	sort.Slice(out.Interfaces, func(i, j int) bool {
		a, b := out.Interfaces[i], out.Interfaces[j]
		return a.SentBytesTotal+a.RecvBytesTotal > b.SentBytesTotal+b.RecvBytesTotal
	})
	out.SentBytesPerSec, out.RecvBytesPerSec = round(out.SentBytesPerSec), round(out.RecvBytesPerSec)
	return out
}

// UsefulInterface skips loopback interfaces and ones that never moved a byte.
func UsefulInterface(c net.IOCountersStat) bool {
	n := strings.ToLower(c.Name)
	if n == "lo" || n == "lo0" || strings.Contains(n, "loopback") {
		return false
	}
	return c.BytesSent > 0 || c.BytesRecv > 0
}

// skippedFSTypes are pseudo or virtual filesystems with no meaningful usage.
var skippedFSTypes = map[string]bool{
	"devfs": true, "autofs": true, "nullfs": true, "lifs": true, "fdesc": true,
}

// IncludeVolume reports whether a mounted volume is worth reporting. On macOS
// the APFS helper volumes under /System/Volumes (VM, Preboot, Update, ...)
// share space with the Data volume and only add noise, so only Data is kept.
func IncludeVolume(p disk.PartitionStat) bool {
	if skippedFSTypes[strings.ToLower(p.Fstype)] {
		return false
	}
	if strings.HasPrefix(p.Mountpoint, "/System/Volumes/") && p.Mountpoint != "/System/Volumes/Data" {
		return false
	}
	return true
}

// Volumes lists mounted volumes with their size and usage.
func Volumes(ctx context.Context) ([]Volume, error) {
	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		return nil, err
	}
	out := []Volume{}
	seen := map[string]bool{}
	for _, p := range parts {
		if !IncludeVolume(p) || seen[p.Mountpoint] {
			continue
		}
		seen[p.Mountpoint] = true
		u, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil || u.Total == 0 {
			continue
		}
		out = append(out, Volume{
			Mountpoint: p.Mountpoint, Device: p.Device, FSType: p.Fstype,
			TotalBytes: u.Total, UsedBytes: u.Used, FreeBytes: u.Free, UsedPct: round(u.UsedPercent),
		})
	}
	return out, nil
}

func round(f float64) float64 {
	if f < 0 {
		return -round(-f)
	}
	return float64(int64(f*100+0.5)) / 100
}
