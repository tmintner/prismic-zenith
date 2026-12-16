package dataapi

// MetricInfo describes one metric Zenith records in the history database.
type MetricInfo struct {
	Name        string   `json:"name"`
	Labels      []string `json:"labels,omitempty"`
	Unit        string   `json:"unit"`
	Platforms   []string `json:"platforms"`
	Cadence     string   `json:"cadence"`
	Description string   `json:"description"`
}

// Endpoint describes one /data endpoint.
type Endpoint struct {
	Path        string `json:"path"`
	Params      string `json:"params,omitempty"`
	Description string `json:"description"`
}

// SchemaInfo is returned by /data/schema.
type SchemaInfo struct {
	Approach  string       `json:"approach"`
	Live      []Endpoint   `json:"live"`
	History   []Endpoint   `json:"history"`
	SQLTables string       `json:"sql_tables"`
	Metrics   []MetricInfo `json:"metrics"`
	Notes     []string     `json:"notes"`
}

var both = []string{"darwin", "windows"}

// Schema documents the endpoints and what the collectors in pkg/collector
// record. Keep it in sync when metrics change.
var Schema = SchemaInfo{
	Approach: "Answer questions about now from the live endpoints (read from the OS at request time). Use history only when the question is about the past (\"today\", \"last 24 hours\", \"this morning\", \"since Monday\", trends, peaks). Logs are always read live from the OS, which keeps its own log history.",
	Live: []Endpoint{
		{Path: "/data/live/system", Params: "sample (default 1s)", Description: "CPU %, load averages, memory and swap, uptime, volumes (size/used/free), network throughput per interface during the sample and bytes since boot."},
		{Path: "/data/live/processes", Params: "sort=cpu|memory, limit (15), name (substring), by=pid|name (name sums processes sharing a name), sample (1s)", Description: "Top processes right now. cpu_pct is percent of one core averaged over the sample. Processes owned by other users may be unreadable without admin rights (counted in unreadable)."},
		{Path: "/data/live/logs", Params: "last (15m) or start/end, level=error|fault|warning|info|debug|default, process, subsystem, category, contains, predicate (macOS), channel (Windows, comma-separated), limit (100, max 5000), stats=process|subsystem|category|level, timeout (60s, max 5m)", Description: "The OS's own log, read at request time: macOS unified log via `log show`, Windows Event Log (System and Application by default). Entries are newest first. stats counts matches by a field instead of listing them. level=error includes fault (macOS) and critical (Windows). Windows: process is the event provider, subsystem the channel. Window at most 7d; how far back data exists depends on the OS's retention."},
	},
	History: []Endpoint{
		{Path: "/data/history/sql", Params: "q (one SELECT or WITH statement; GET or POST body), limit (1000, max 20000)", Description: "Read-only SQL over the recorded history. Returns {columns, rows, truncated}."},
		{Path: "/data/history/names", Description: "Recorded metric names with series and sample counts and first/last sample time."},
	},
	SQLTables: "View metrics(name, ts, time, value, labels, process_name, pid, app_name, user_name, source, interface, mountpoint, path, category, root): one row per sample. ts is unix seconds (filter on it: ts >= unixepoch('now', '-24 hours')); time is the same instant as local 'YYYY-MM-DD HH:MM:SS' text for display; labels is the full JSON label object (json_extract(labels, '$.fstype')). Base tables: series(id, name, labels) and samples(series_id, ts, value). SQLite dialect: strftime, datetime(ts, 'unixepoch', 'localtime'), json_extract, window functions.",
	Metrics: []MetricInfo{
		{Name: "cpu_usage_pct", Unit: "percent", Platforms: both, Cadence: "collect_interval (5m)", Description: "System-wide CPU usage over one second at each collection."},
		{Name: "memory_used_mb", Unit: "MiB", Platforms: both, Cadence: "collect_interval (5m)", Description: "System-wide used memory."},
		{Name: "memory_free_mb", Unit: "MiB", Platforms: both, Cadence: "collect_interval (5m)", Description: "Memory available to apps without swapping."},
		{Name: "swap_used_mb", Unit: "MiB", Platforms: both, Cadence: "collect_interval (5m)", Description: "Swap in use."},
		{Name: "process_cpu_pct", Labels: []string{"process_name", "pid"}, Unit: "percent of one core", Platforms: both, Cadence: "collect_interval (5m)", Description: "Average CPU use of each process since the previous collection. Recorded for processes with RSS >= 50 MB or CPU >= 1%."},
		{Name: "process_memory_mb", Labels: []string{"process_name", "pid"}, Unit: "MiB (RSS)", Platforms: both, Cadence: "collect_interval (5m)", Description: "Resident memory per process, same filter as process_cpu_pct."},
		{Name: "network_bytes_sent_total", Labels: []string{"interface"}, Unit: "bytes since boot (counter)", Platforms: both, Cadence: "collect_interval (5m)", Description: "Bytes sent per network interface. Take differences between samples (LAG window function) for traffic per interval; a drop means a reboot."},
		{Name: "network_bytes_received_total", Labels: []string{"interface"}, Unit: "bytes since boot (counter)", Platforms: both, Cadence: "collect_interval (5m)", Description: "Bytes received per network interface; same as network_bytes_sent_total."},
		{Name: "disk_total_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: both, Cadence: "collect_interval (5m)", Description: "Size of each mounted volume. On macOS, / is the read-only system volume and /System/Volumes/Data holds user data; APFS volumes in one container share free space."},
		{Name: "disk_used_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: both, Cadence: "collect_interval (5m)", Description: "Used space per volume."},
		{Name: "disk_free_bytes", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "bytes", Platforms: both, Cadence: "collect_interval (5m)", Description: "Free space per volume (on macOS, excludes purgeable space)."},
		{Name: "disk_used_pct", Labels: []string{"mountpoint", "device", "fstype"}, Unit: "percent", Platforms: both, Cadence: "collect_interval (5m)", Description: "Used space as a percentage of the volume."},
		{Name: "folder_size_bytes", Labels: []string{"path", "root", "depth", "category"}, Unit: "bytes allocated on disk", Platforms: both, Cadence: "disk_scan_interval (6h)", Description: "Largest folders (top disk_scan_top) down to disk_scan_depth levels below each scanned root (home folder by default). category is set when the folder is a known cleanup target."},
		{Name: "folder_file_count", Labels: []string{"path", "root", "depth", "category"}, Unit: "files", Platforms: both, Cadence: "disk_scan_interval (6h)", Description: "Number of files below each folder in folder_size_bytes."},
		{Name: "large_file_bytes", Labels: []string{"path"}, Unit: "bytes allocated on disk", Platforms: both, Cadence: "disk_scan_interval (6h)", Description: "The 50 largest files of at least disk_scan_min_file_mb (256 MB)."},
		{Name: "cleanup_candidate_bytes", Labels: []string{"path", "category"}, Unit: "bytes allocated on disk", Platforms: both, Cadence: "disk_scan_interval (6h)", Description: "Folders of kinds that are usually safe to clear (caches, node_modules, Xcode DerivedData, simulators, Trash, Downloads, ...), found at any depth, 50 MB or larger. /data/disk/scan has a hint for each."},
		{Name: "disk_scan_bytes", Labels: []string{"root"}, Unit: "bytes", Platforms: both, Cadence: "disk_scan_interval (6h)", Description: "Total size of each scanned root; disk_scan_files and disk_scan_errors (unreadable folders) use the same label, and disk_scan_duration_seconds times the scan."},
		{Name: "srum_app_bytes_read_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "bytes", Platforms: []string{"windows"}, Cadence: "live: 5m (cumulative per process, no source label); SRUM: one row per ~1h period (source='srum')", Description: "Disk bytes read per app."},
		{Name: "srum_app_bytes_written_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "bytes", Platforms: []string{"windows"}, Cadence: "live: 5m (cumulative per process, no source label); SRUM: one row per ~1h period (source='srum')", Description: "Disk bytes written per app."},
		{Name: "srum_app_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period (source='srum')", Description: "CPU cycles per app from SRUM."},
		{Name: "srum_app_foreground_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period (source='srum')", Description: "Foreground CPU cycles per app from SRUM."},
		{Name: "srum_app_background_cycle_time_total", Labels: []string{"app_name", "user_name", "source"}, Unit: "CPU cycles", Platforms: []string{"windows"}, Cadence: "one row per ~1h SRUM period (source='srum')", Description: "Background CPU cycles per app from SRUM."},
		{Name: "srum_app_duration_ms", Labels: []string{"app_name", "user_name"}, Unit: "milliseconds", Platforms: []string{"windows"}, Cadence: "collect_interval (5m)", Description: "Uptime of each live process."},
	},
	Notes: []string{
		"History only covers the time zenith-server has been running, and samples older than history_retention (default 30 days) are deleted. Say so when the requested period starts before the first sample (see /data/history/names).",
		"Always filter on name and ts first: WHERE name = 'process_cpu_pct' AND ts >= unixepoch('now', '-24 hours').",
		"process_* metrics have one series per pid, so an app with several processes (Chrome helpers) or one that restarted appears several times: aggregate with GROUP BY process_name. For per-app CPU at each collection, SUM(value) GROUP BY process_name, ts, then average or max those sums.",
		"Samples are every collect_interval (default 5m); a process that ran briefly between collections can be missed.",
		"Folder scan metrics are written once per disk_scan_interval (6h). For the current tree, hints and modification times, prefer /data/disk/scan.",
		"SRUM rows (source = 'srum') each hold about one hour of usage at their own timestamp: SUM them for totals. CPU values are cycle counts, so compare apps relative to each other. Windows only adds SRUM rows when it flushes (about hourly), so the latest hour is missing; use the live endpoints for now. Live srum_app_bytes_* rows (source IS NULL) are cumulative per process: don't add them to SRUM sums.",
	},
}
