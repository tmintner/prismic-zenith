package dataapi

// MetricInfo describes one metric Zenith writes to VictoriaMetrics.
type MetricInfo struct {
	Name        string   `json:"name"`
	Labels      []string `json:"labels,omitempty"`
	Unit        string   `json:"unit"`
	Platforms   []string `json:"platforms"`
	Cadence     string   `json:"cadence"`
	Description string   `json:"description"`
}

// LogField describes one field of the log entries Zenith writes to VictoriaLogs.
type LogField struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SchemaInfo is returned by /data/schema.
type SchemaInfo struct {
	Metrics   []MetricInfo `json:"metrics"`
	LogFields []LogField   `json:"log_fields"`
	Notes     []string     `json:"notes"`
}

// Schema documents what the collectors in pkg/collector write. Keep it in
// sync when metrics or log fields change.
var Schema = SchemaInfo{
	Metrics: []MetricInfo{
		{Name: "cpu_usage_pct", Unit: "percent", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "System-wide CPU usage."},
		{Name: "memory_used_mb", Unit: "MiB", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "System-wide used memory."},
		{Name: "memory_free_mb", Unit: "MiB", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "System-wide free memory."},
		{Name: "process_cpu_pct", Labels: []string{"process_name", "pid"}, Unit: "percent of one core", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Per-process CPU usage. On macOS only processes with RSS > 50 MB are recorded."},
		{Name: "process_memory_mb", Labels: []string{"process_name", "pid"}, Unit: "MiB (RSS)", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Per-process resident memory. On macOS only processes with RSS > 50 MB are recorded."},
		{Name: "disk_total_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Size of each mounted volume. On macOS, / is the read-only system volume and /System/Volumes/Data holds user data; APFS volumes in one container share free space."},
		{Name: "disk_used_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Used space per volume."},
		{Name: "disk_free_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Free space per volume (on macOS, excludes purgeable space)."},
		{Name: "disk_used_pct", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "percent", Platforms: []string{"darwin", "windows"}, Cadence: "collect_interval (5m)", Description: "Used space as a percentage of the volume."},
		{Name: "folder_size_bytes", Labels: []string{"path", "root", "depth", "category"}, Unit: "bytes allocated on disk", Platforms: []string{"darwin", "windows"}, Cadence: "disk_scan_interval (6h)", Description: "Largest folders (top disk_scan_top) down to disk_scan_depth levels below each scanned root (home folder by default). category is set when the folder is a known cleanup target."},
		{Name: "folder_file_count", Labels: []string{"path", "root", "depth", "category"}, Unit: "files", Platforms: []string{"darwin", "windows"}, Cadence: "disk_scan_interval (6h)", Description: "Number of files below each folder in folder_size_bytes."},
		{Name: "large_file_bytes", Labels: []string{"path"}, Unit: "bytes allocated on disk", Platforms: []string{"darwin", "windows"}, Cadence: "disk_scan_interval (6h)", Description: "The 50 largest files of at least disk_scan_min_file_mb (256 MB)."},
		{Name: "cleanup_candidate_bytes", Labels: []string{"path", "category"}, Unit: "bytes allocated on disk", Platforms: []string{"darwin", "windows"}, Cadence: "disk_scan_interval (6h)", Description: "Folders of kinds that are usually safe to clear (caches, node_modules, Xcode DerivedData, simulators, Trash, Downloads, ...), found at any depth, 50 MB or larger. /data/disk/scan has a hint for each."},
		{Name: "disk_scan_bytes", Labels: []string{"root"}, Unit: "bytes", Platforms: []string{"darwin", "windows"}, Cadence: "disk_scan_interval (6h)", Description: "Total size of each scanned root; disk_scan_files and disk_scan_errors (unreadable folders) use the same label, and disk_scan_duration_seconds times the scan."},
		{Name: "srum_network_bytes_sent_total", Unit: "bytes (cumulative counter)", Platforms: []string{"windows"}, Cadence: "collect_interval (5m)", Description: "Live system-wide network bytes sent since boot; use increase()/rate()."},
		{Name: "srum_network_bytes_received_total", Unit: "bytes (cumulative counter)", Platforms: []string{"windows"}, Cadence: "collect_interval (5m)", Description: "Live system-wide network bytes received since boot; use increase()/rate()."},
		{Name: "srum_app_bytes_read_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "bytes", Platforms: []string{"windows"}, Cadence: "live: 5m (cumulative per process, no source label); SRUM: read every collect_interval, one row per ~1h period (source=\"srum\")", Description: "Disk bytes read per app."},
		{Name: "srum_app_bytes_written_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "bytes", Platforms: []string{"windows"}, Cadence: "live: 5m (cumulative per process, no source label); SRUM: read every collect_interval, one row per ~1h period (source=\"srum\")", Description: "Disk bytes written per app."},
		{Name: "srum_app_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period, read every collect_interval (source=\"srum\")", Description: "CPU cycles per app from SRUM."},
		{Name: "srum_app_foreground_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period (source=\"srum\")", Description: "Foreground CPU cycles per app from SRUM."},
		{Name: "srum_app_background_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period (source=\"srum\")", Description: "Background CPU cycles per app from SRUM."},
		{Name: "srum_app_duration_ms", Labels: []string{"app_name", "user_name"}, Unit: "milliseconds", Platforms: []string{"windows"}, Cadence: "collect_interval (5m)", Description: "Uptime of each live process."},
	},
	LogFields: []LogField{
		{Name: "_time", Description: "Event time as reported by the OS. Used by _time: filters, start/end and sort by (_time desc). Entries stored before the ingestion fix have the ingestion time here and the OS time in a separate timestamp string field."},
		{Name: "processName", Description: "Process that logged the event."},
		{Name: "processID", Description: "Process ID."},
		{Name: "subsystem", Description: "macOS subsystem, or the Windows event log/provider."},
		{Name: "category", Description: "macOS category."},
		{Name: "messageType", Description: "Level: Default, Info, Debug, Error, Fault (macOS; signpost/activity events have none); critical, error, warning, info, debug (Windows)."},
		{Name: "_msg", Description: "Message text. Plain word and phrase filters (error, \"link down\") search it. Entries stored before the ingestion fix have a \"missing _msg field\" placeholder here and the text in eventMessage; match both with (_msg:\"x\" OR eventMessage:\"x\")."},
	},
	Notes: []string{
		"System-wide metrics carry a constant host=\"localhost\" label. process_* metrics have one series per pid, so an app with several processes (or one that restarted) appears several times: aggregate with sum by (process_name) (...) or max by (process_name) (...).",
		"Folder scan metrics are written once per disk_scan_interval (default 6h), so instant queries need a long lookback: last_over_time(folder_size_bytes[7h]). For the current tree, hints and modification times, prefer /data/disk/scan, which returns the latest scan report as JSON.",
		"Right after zenith-server starts, instant queries may return nothing for about 30s: VictoriaMetrics hides the newest samples from search for that long.",
		"Metrics are sampled every collect_interval (default 5m), so use range functions over windows of at least 5m, e.g. avg_over_time(cpu_usage_pct[1h]), max_over_time(...), quantile_over_time(0.95, ...).",
		"Instant queries default to step=4200 (70 min lookback) so the latest 5m and hourly samples are both found.",
		"SRUM rows (source=\"srum\") each hold about one hour of usage at their real timestamp: sum them with sum_over_time(m{source=\"srum\"}[24h]) for totals; use last_over_time(...[3h]) for the latest period. Zenith reads SRUDB.dat every collect_interval, but Windows only adds rows when it flushes SRUM (about hourly), so the newest hour of usage is not available yet; there is no source=\"srum_registry\" data (see docs/srum-registry.md).",
		"Logs queries default to the last 24h (unless the query contains its own _time: filter, e.g. _time:1h or _time:7d) and 200 entries; and use LogsQL pipes such as '| stats by (processName) count() hits | sort by (hits desc) | limit 20' to aggregate instead of pulling raw lines.",
		"LogsQL word filters are case-sensitive; use i(...) for case-insensitive matches, e.g. messageType:i(error).",
	},
}
