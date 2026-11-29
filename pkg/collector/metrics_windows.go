//go:build windows

package collector

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"zenith/pkg/db"

	"github.com/Velocidex/ordereddict"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/windows"
	"www.velocidex.com/golang/go-ese/parser"
)

func CollectMetrics(database *db.VictoriaDB) error {
	type result struct {
		name string
		err  error
	}

	collectors := []struct {
		name string
		fn   func(*db.VictoriaDB) error
	}{
		{"CPU", collectCPUMetrics},
		{"Memory", collectMemoryMetrics},
		{"Process", CollectProcessMetrics},
		{"Network", collectNetworkMetrics},
		{"ProcessIO", collectProcessIOMetrics},
		{"Disk", collectDiskUsage},
	}

	results := make(chan result, len(collectors))

	for _, c := range collectors {
		c := c // capture loop variable
		go func() {
			results <- result{c.name, c.fn(database)}
		}()
	}

	for range collectors {
		r := <-results
		if r.err != nil {
			fmt.Printf("failed to collect %s metrics: %v\n", r.name, r.err)
		}
	}

	return nil
}

func collectCPUMetrics(database *db.VictoriaDB) error {
	percent, err := cpu.Percent(time.Second, false)
	if err != nil {
		return err
	}
	if len(percent) > 0 {
		labels := map[string]string{"host": "localhost"}
		return database.InsertMetric("cpu_usage_pct", percent[0], labels)
	}
	return nil
}

func collectMemoryMetrics(database *db.VictoriaDB) error {
	v, err := mem.VirtualMemory()
	if err != nil {
		return err
	}

	labels := map[string]string{"host": "localhost"}
	database.InsertMetric("memory_used_mb", float64(v.Used)/1024/1024, labels)
	database.InsertMetric("memory_free_mb", float64(v.Free)/1024/1024, labels)
	return nil
}

func CollectProcessMetrics(database *db.VictoriaDB) error {
	procs, err := process.Processes()
	if err != nil {
		return err
	}

	for _, p := range procs {
		// Filter out processes with low memory usage to reduce noise
		memInfo, err := p.MemoryInfo()
		if err != nil || memInfo.RSS < 50*1024*1024 { // 50MB
			continue
		}

		name, err := p.Name()
		if err != nil {
			name = "unknown"
		}

		labels := map[string]string{
			"pid":          strconv.Itoa(int(p.Pid)),
			"process_name": name,
		}
		database.InsertMetric("process_memory_mb", float64(memInfo.RSS)/1024/1024, labels)

		cpuPct, err := p.CPUPercent()
		if err == nil && cpuPct > 1.0 {
			database.InsertMetric("process_cpu_pct", cpuPct, labels)
		}
	}
	return nil
}

func collectNetworkMetrics(database *db.VictoriaDB) error {
	counters, err := net.IOCounters(true) // per interface
	if err != nil {
		return err
	}

	for _, c := range counters {
		labels := map[string]string{
			"interface": c.Name,
		}
		database.InsertMetric("srum_network_bytes_sent_total", float64(c.BytesSent), labels)
		database.InsertMetric("srum_network_bytes_received_total", float64(c.BytesRecv), labels)
	}
	return nil
}

// collectProcessIOMetrics collects per-process disk I/O counters, duration, and
// user identity using Windows APIs via gopsutil every 5 minutes.
func collectProcessIOMetrics(database *db.VictoriaDB) error {
	procs, err := process.Processes()
	if err != nil {
		return err
	}

	nowMs := time.Now().UnixMilli()

	for _, p := range procs {
		ioStat, err := p.IOCounters()
		if err != nil {
			continue // skip processes we can't read
		}

		// Prefer full exe path; fall back to process name
		appName, err := p.Exe()
		if err != nil || appName == "" {
			appName, _ = p.Name()
		}
		if appName == "" {
			continue
		}
		appName = strings.ReplaceAll(appName, `\`, "/")

		// Resolve username for this process
		userName, _ := p.Username()
		if userName == "" {
			userName = "unknown"
		}
		// Strip domain prefix (DOMAIN\user → user)
		if idx := strings.LastIndex(userName, `\`); idx >= 0 {
			userName = userName[idx+1:]
		}

		// Compute duration from process create time
		createMs, err := p.CreateTime()
		var durationMs float64
		if err == nil {
			durationMs = float64(nowMs - createMs)
		}

		labels := map[string]string{
			"app_name":  appName,
			"user_name": userName,
		}

		if ioStat.ReadBytes > 0 || ioStat.WriteBytes > 0 {
			database.InsertMetric("srum_app_bytes_read_total", float64(ioStat.ReadBytes), labels)
			database.InsertMetric("srum_app_bytes_written_total", float64(ioStat.WriteBytes), labels)
		}
		if durationMs > 0 {
			database.InsertMetric("srum_app_duration_ms", durationMs, labels)
		}
	}
	return nil
}

const (
	srumDbPath           = "C:\\Windows\\System32\\sru\\SRUDB.dat"
	srumIdMapTable       = "SruDbIdMapTable" // Primary name
	srumIdMapTableAlt    = "SrumIdMapTable"  // Alternative name
	srumAppResourceTable = "{D10CA2FE-6FCF-4F6D-848E-B2E99266FA89}"
)

func CollectSrumHistoricalMetrics(database *db.VictoriaDB) (err error) {
	// Recover from panics in the third-party ESE parser
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("SRUM parsing panicked (likely dirty SRUDB.dat): %v", r)
		}
	}()

	// SRUDB.dat only gains rows when Windows flushes SRUM (about hourly), so
	// skip the VSS copy when the live file hasn't changed since the last read.
	state := loadSrumState(srumStateFile)
	now := time.Now()
	var modTime time.Time
	if fi, statErr := os.Stat(srumDbPath); statErr == nil {
		modTime = fi.ModTime()
	}
	if !srumDbNeedsRead(state, modTime, now) {
		return nil
	}

	// 1. Copy SRUDB.dat to a temporary location because it's locked by the system
	tempDir := os.TempDir()
	destPath := filepath.Join(tempDir, "SRUDB_zenith_copy.dat")

	// Ensure cleanup
	defer os.Remove(destPath)

	// Use WMI via PowerShell to create a VSS snapshot of C: (Supported on Windows 10/11 Client & Server)
	// This safely bypasses the DiagTrack exclusive lock on SRUDB.dat
	psScript := `$vss = (Get-WmiObject -List Win32_ShadowCopy).Create('C:\', 'ClientAccessible'); $shadow = Get-WmiObject Win32_ShadowCopy | Where-Object { $_.ID -eq $vss.ShadowID }; Write-Output ($shadow.DeviceObject + "|||" + $vss.ShadowID)`

	cmd := exec.Command("powershell", "-NoProfile", "-Command", psScript)
	outputBytes, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(outputBytes))

	if err != nil {
		fmt.Printf("warning: WMI failed to create VSS snapshot: %v, output: %s\n", err, output)
		// Fallback to direct raw copy
		if err := copyFile(srumDbPath, destPath); err != nil {
			return fmt.Errorf("failed to copy SRUDB.dat directly after VSS failure: %w", err)
		}
	} else {
		// Parse the newly created Shadow Copy Volume Name and ID
		parts := strings.Split(output, "|||")
		if len(parts) != 2 {
			fmt.Printf("warning: could not parse WMI VSS output: %s\n", output)
			if err := copyFile(srumDbPath, destPath); err != nil {
				return fmt.Errorf("failed to copy SRUDB.dat directly after VSS parse failure: %w", err)
			}
		} else {
			shadowVolumeRoot := strings.TrimSpace(parts[0])
			shadowID := strings.TrimSpace(parts[1])

			// Schedule cleanup of the specific VSS snapshot we just made
			defer func(id string) {
				cleanupScript := fmt.Sprintf(`(Get-WmiObject Win32_ShadowCopy | Where-Object { $_.ID -eq '%s' }).Delete()`, id)
				exec.Command("powershell", "-NoProfile", "-Command", cleanupScript).Run()
			}(shadowID)

			vssSrumPath := shadowVolumeRoot + `\Windows\System32\sru\SRUDB.dat`
			if err := copyFile(vssSrumPath, destPath); err != nil {
				return fmt.Errorf("failed to copy SRUDB.dat from VSS snapshot path %s: %w", vssSrumPath, err)
			}
		}
	}

	// 2. Create ESE Context
	f, err := os.Open(destPath)
	if err != nil {
		return err
	}
	defer f.Close()

	eseCtx, err := parser.NewESEContext(f)
	if err != nil {
		return fmt.Errorf("failed to create ESE context: %w", err)
	}

	// 3. Read Database Catalog
	catalog, err := parser.ReadCatalog(eseCtx)
	if err != nil {
		return fmt.Errorf("failed to read ESE catalog: %w", err)
	}

	// 4. Read SruDbIdMapTable: app/service/package names, and user SIDs (IdType 3)
	appIdMap := make(map[int32]string)  // appId  → app path
	userIdMap := make(map[int32]string) // userId → SID string

	firstRowPrinted := false
	parseSrumIdMap := func(row *ordereddict.Dict) error {
		if !firstRowPrinted {
			fmt.Printf("srum debug map keys: %v\n", row.Keys())
			firstRowPrinted = true
		}
		entry, ok := parseSrumIdMapRow(row)
		if !ok {
			return nil
		}
		if entry.IsUser {
			userIdMap[entry.ID] = entry.Value
		} else {
			appIdMap[entry.ID] = entry.Value
		}
		return nil
	}

	err = catalog.DumpTable(srumIdMapTable, parseSrumIdMap)
	if err != nil {
		fmt.Printf("srum warning: %s not found, trying fallback %s\n", srumIdMapTable, srumIdMapTableAlt)
		err = catalog.DumpTable(srumIdMapTableAlt, parseSrumIdMap)
		if err != nil {
			fmt.Printf("srum warning: both %s and fallback %s not found in catalog\n", srumIdMapTable, srumIdMapTableAlt)
		}
	}
	fmt.Printf("srum debug: mapped %d app IDs, %d user IDs\n", len(appIdMap), len(userIdMap))

	// 5. Read the whole Application Resource Usage table, keeping only rows
	// newer than the last run. Each row covers one period (about an hour) and
	// is stored at its own SRUM timestamp.
	usernames := make(map[string]string) // SID → account name cache

	var rows []srumUsage
	var newest, oldest time.Time
	parsed, skippedTime, skippedApp := 0, 0, 0
	usageKeysPrinted := false

	err = catalog.DumpTable(srumAppResourceTable, func(row *ordereddict.Dict) error {
		parsed++
		if !usageKeysPrinted {
			fmt.Printf("srum debug usage keys: %v\n", row.Keys())
			usageKeysPrinted = true
		}

		u, ok := parseSrumUsageRow(row)
		if !ok || u.Time.After(now.Add(time.Hour)) {
			skippedTime++
			return nil
		}
		if !u.Time.After(state.LastTimestamp) {
			return nil // already ingested
		}

		appId, ok := dictInt64(row, "AppId")
		if !ok {
			skippedApp++
			return nil
		}
		appName := appIdMap[int32(appId)]
		if appName == "" {
			skippedApp++
			return nil
		}
		u.App = appName

		u.User = "unknown"
		if userId, ok := dictInt64(row, "UserId"); ok {
			if sid := userIdMap[int32(userId)]; sid != "" {
				name, cached := usernames[sid]
				if !cached {
					name = sidToUsername(sid)
					usernames[sid] = name
				}
				u.User = name
			}
		}

		if oldest.IsZero() || u.Time.Before(oldest) {
			oldest = u.Time
		}
		if u.Time.After(newest) {
			newest = u.Time
		}
		rows = append(rows, u)
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to dump usage table: %w", err)
	}

	samples := buildSrumSamples(rows)
	if err := database.InsertMetricSamples(samples); err != nil {
		return fmt.Errorf("failed to insert SRUM metrics: %w", err)
	}

	fmt.Printf("srum debug: parsed %d rows, %d new (%s to %s), %d samples inserted; skipped %d with bad timestamps, %d with unknown app\n",
		parsed, len(rows), oldest.Format(time.RFC3339), newest.Format(time.RFC3339), len(samples), skippedTime, skippedApp)

	if newest.After(state.LastTimestamp) {
		state.LastTimestamp = newest
	}
	state.LastRead = now
	state.LastFileModTime = modTime
	if err := saveSrumState(srumStateFile, state); err != nil {
		fmt.Printf("srum warning: failed to save %s: %v\n", srumStateFile, err)
	}

	return nil
}

// sidToUsername resolves a Windows SID string (e.g. "S-1-5-21-...") to a
// human-readable account name using LookupAccountSid.
func sidToUsername(sidStr string) string {
	sid, err := windows.StringToSid(sidStr)
	if err != nil {
		// SID string might actually be a decoded blob that isn't a proper SID;
		// return the raw string trimmed of garbage.
		return strings.TrimSpace(sidStr)
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sidStr
	}
	if domain != "" {
		return domain + "\\" + account
	}
	return account
}

func copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destFile.Close()

	_, err = io.Copy(destFile, sourceFile)
	return err
}
