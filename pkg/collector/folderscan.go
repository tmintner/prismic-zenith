package collector

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenith/pkg/db"
)

// DiskScanFile holds the latest folder scan report, served by /data/disk/scan.
const DiskScanFile = "zenith_disk_scan.json"

// minCleanupBytes hides cleanup candidates too small to be worth mentioning.
const minCleanupBytes = 50 << 20 // 50 MiB

// ScanOptions configures ScanFolders.
type ScanOptions struct {
	Roots        []string      // folders to scan; empty means the user's home folder
	MaxDepth     int           // record folders down to this many levels below a root
	TopFolders   int           // keep this many largest folders
	TopFiles     int           // keep this many largest files
	MinFileBytes int64         // only files at least this large count as large files
	Timeout      time.Duration // stop scanning after this long (0 = no limit)
}

// FolderEntry is one folder and everything below it.
type FolderEntry struct {
	Path     string `json:"path"`
	Root     string `json:"root"`
	Depth    int    `json:"depth"`
	Bytes    int64  `json:"bytes"`
	Files    int64  `json:"files"`
	Category string `json:"category,omitempty"`
}

// FileEntry is one large file.
type FileEntry struct {
	Path     string    `json:"path"`
	Bytes    int64     `json:"bytes"`
	Modified time.Time `json:"modified"`
}

// CleanupCandidate is a folder of a kind that is usually safe to clear or
// shrink (caches, build output, dependency folders, the Trash).
type CleanupCandidate struct {
	Path     string `json:"path"`
	Category string `json:"category"`
	Hint     string `json:"hint"`
	Bytes    int64  `json:"bytes"`
	Files    int64  `json:"files"`
}

// RootSummary totals one scanned root.
type RootSummary struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Files  int64  `json:"files"`
	Errors int    `json:"errors"`
}

// ScanReport is the result of ScanFolders.
type ScanReport struct {
	StartedAt       time.Time          `json:"started_at"`
	FinishedAt      time.Time          `json:"finished_at"`
	DurationSeconds float64            `json:"duration_seconds"`
	TimedOut        bool               `json:"timed_out"`
	Notes           []string           `json:"notes"`
	Roots           []RootSummary      `json:"roots"`
	Folders         []FolderEntry      `json:"folders"`
	LargeFiles      []FileEntry        `json:"large_files"`
	Cleanup         []CleanupCandidate `json:"cleanup_candidates"`
}

type cleanupRule struct {
	category, hint string
}

// cleanupByName matches a folder's own name anywhere in the tree.
var cleanupByName = map[string]cleanupRule{
	"node_modules": {"node_modules", "JavaScript dependencies; reinstall with npm/yarn/pnpm install when the project is needed again"},
	".venv":        {"python-venv", "Python virtual environment; recreate from requirements when needed"},
	".pnpm-store":  {"pnpm-store", "pnpm package store; prune with `pnpm store prune`"},
	"DerivedData":  {"xcode-derived-data", "Xcode build output; safe to delete, Xcode rebuilds it"},
}

// cleanupByHomePath matches paths relative to the home folder ("/"-separated).
var cleanupByHomePath = map[string]cleanupRule{
	"Library/Caches":                   {"app-caches", "Application caches; apps recreate them, but quit apps first"},
	".cache":                           {"cache", "Tool caches (pip, huggingface, etc.); usually safe to clear"},
	".Trash":                           {"trash", "Files in the Trash; empty the Trash to free the space"},
	"Downloads":                        {"downloads", "Downloaded files; review and delete what you no longer need"},
	".npm":                             {"npm-cache", "npm cache; clear with `npm cache clean --force`"},
	"go/pkg/mod":                       {"go-module-cache", "Go module cache; clear with `go clean -modcache`"},
	".gradle/caches":                   {"gradle-cache", "Gradle caches; safe to delete, Gradle downloads again"},
	".m2/repository":                   {"maven-repo", "Maven local repository; safe to delete, Maven downloads again"},
	".cargo/registry":                  {"cargo-registry", "Cargo registry cache; safe to delete"},
	"Library/Developer/Xcode/Archives": {"xcode-archives", "Old Xcode app archives; delete ones you no longer ship"},
	"Library/Developer/Xcode/iOS DeviceSupport":     {"xcode-device-support", "Debug symbols for old iOS versions; safe to delete"},
	"Library/Developer/CoreSimulator/Devices":       {"ios-simulators", "iOS simulators; remove unused ones with `xcrun simctl delete unavailable`"},
	"Library/Developer/CoreSimulator/Caches":        {"simulator-caches", "Simulator caches; safe to delete"},
	"Library/Containers/com.docker.docker":          {"docker", "Docker disk image; prune with `docker system prune`"},
	"Library/Application Support/MobileSync/Backup": {"ios-backups", "Local iPhone/iPad backups; delete old ones in Finder"},
	"Library/Logs":            {"logs", "Application logs; usually safe to clear"},
	"AppData/Local/Temp":      {"temp", "Windows temporary files; clear with Disk Cleanup or Storage Sense"},
	"AppData/Local/npm-cache": {"npm-cache", "npm cache; clear with `npm cache clean --force`"},
	"AppData/Local/pip/Cache": {"pip-cache", "pip cache; clear with `pip cache purge`"},
}

func classify(path, home string) (cleanupRule, bool) {
	if r, ok := cleanupByName[filepath.Base(path)]; ok {
		return r, true
	}
	if home == "" {
		return cleanupRule{}, false
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return cleanupRule{}, false
	}
	rel = filepath.ToSlash(rel)
	for p, r := range cleanupByHomePath {
		if strings.EqualFold(rel, p) {
			return r, true
		}
	}
	return cleanupRule{}, false
}

type scanner struct {
	ctx     context.Context
	opts    ScanOptions
	home    string
	root    string
	rootDev uint64
	errors  int

	folders []FolderEntry
	files   []FileEntry
	cleanup []CleanupCandidate
}

// walk returns the allocated bytes and file count below path.
func (s *scanner) walk(path string, depth int, inCandidate bool) (int64, int64) {
	if s.ctx.Err() != nil {
		return 0, 0
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		s.errors++
		return 0, 0
	}
	rule, isCandidate := cleanupRule{}, false
	if !inCandidate {
		rule, isCandidate = classify(path, s.home)
	}

	var bytes, files int64
	for _, e := range entries {
		if e.Type()&fs.ModeSymlink != 0 {
			continue // never follow links
		}
		full := filepath.Join(path, e.Name())
		info, err := e.Info()
		if err != nil {
			s.errors++
			continue
		}
		if e.IsDir() {
			if dev, ok := deviceOf(info); ok && dev != s.rootDev {
				continue // another volume mounted here
			}
			b, f := s.walk(full, depth+1, inCandidate || isCandidate)
			bytes += b
			files += f
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		size := allocatedBytes(info)
		bytes += size
		files++
		if s.opts.MinFileBytes > 0 && size >= s.opts.MinFileBytes {
			s.files = append(s.files, FileEntry{Path: full, Bytes: size, Modified: info.ModTime().UTC()})
		}
	}

	if depth >= 1 && depth <= s.opts.MaxDepth {
		f := FolderEntry{Path: path, Root: s.root, Depth: depth, Bytes: bytes, Files: files}
		if isCandidate {
			f.Category = rule.category
		}
		s.folders = append(s.folders, f)
	}
	if isCandidate && bytes >= minCleanupBytes {
		s.cleanup = append(s.cleanup, CleanupCandidate{Path: path, Category: rule.category, Hint: rule.hint, Bytes: bytes, Files: files})
	}
	return bytes, files
}

// ScanFolders walks each root and reports the largest folders and files and
// any cleanup candidates. It never follows symbolic links or crosses into
// other mounted volumes. Unreadable folders are counted in RootSummary.Errors.
func ScanFolders(opts ScanOptions) ScanReport {
	home, _ := os.UserHomeDir()
	if len(opts.Roots) == 0 && home != "" {
		opts.Roots = []string{home}
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 3
	}
	if opts.TopFolders <= 0 {
		opts.TopFolders = 100
	}
	if opts.TopFiles <= 0 {
		opts.TopFiles = 50
	}

	ctx := context.Background()
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	report := ScanReport{StartedAt: time.Now().UTC()}
	var folders []FolderEntry
	var files []FileEntry
	var cleanup []CleanupCandidate
	for _, root := range opts.Roots {
		root = filepath.Clean(root)
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			report.Roots = append(report.Roots, RootSummary{Path: root, Errors: 1})
			continue
		}
		s := &scanner{ctx: ctx, opts: opts, home: home, root: root}
		s.rootDev, _ = deviceOf(info)
		bytes, n := s.walk(root, 0, false)
		report.Roots = append(report.Roots, RootSummary{Path: root, Bytes: bytes, Files: n, Errors: s.errors})
		folders = append(folders, s.folders...)
		files = append(files, s.files...)
		cleanup = append(cleanup, s.cleanup...)
	}
	report.TimedOut = ctx.Err() != nil

	sort.Slice(folders, func(i, j int) bool {
		if folders[i].Bytes != folders[j].Bytes {
			return folders[i].Bytes > folders[j].Bytes
		}
		return folders[i].Depth < folders[j].Depth // parents before equal-sized children
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Bytes > files[j].Bytes })
	sort.Slice(cleanup, func(i, j int) bool { return cleanup[i].Bytes > cleanup[j].Bytes })
	report.Folders = trim(folders, opts.TopFolders)
	report.LargeFiles = trim(files, opts.TopFiles)
	report.Cleanup = trim(cleanup, opts.TopFolders)

	report.FinishedAt = time.Now().UTC()
	report.DurationSeconds = report.FinishedAt.Sub(report.StartedAt).Seconds()
	report.Notes = []string{
		"Sizes are allocated bytes on disk (sparse and cloud-only files count only what is stored locally).",
		"Folders are listed down to depth " + strconv.Itoa(opts.MaxDepth) + " below each root; cleanup candidates are found at any depth.",
		"Errors count folders that could not be read, usually because of macOS privacy permissions (grant Full Disk Access to the app running zenith-server for a complete scan).",
	}
	if report.TimedOut {
		report.Notes = append(report.Notes, "The scan hit its time limit, so totals are incomplete.")
	}
	return report
}

func trim[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	if s == nil {
		return []T{}
	}
	return s
}

// SaveScanReport writes the report as JSON, replacing the file atomically.
func SaveScanReport(path string, r ScanReport) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ScanSamples converts a report into metric samples stamped at its finish
// time, so folder sizes can be graphed over time.
func ScanSamples(r ScanReport) []db.MetricSample {
	t := r.FinishedAt
	var out []db.MetricSample
	add := func(name string, v float64, labels map[string]string) {
		out = append(out, db.MetricSample{Name: name, Value: v, Labels: labels, Time: t})
	}
	for _, root := range r.Roots {
		l := map[string]string{"root": root.Path}
		add("disk_scan_bytes", float64(root.Bytes), l)
		add("disk_scan_files", float64(root.Files), l)
		add("disk_scan_errors", float64(root.Errors), l)
	}
	add("disk_scan_duration_seconds", r.DurationSeconds, nil)
	for _, f := range r.Folders {
		l := map[string]string{"path": f.Path, "root": f.Root, "depth": strconv.Itoa(f.Depth)}
		if f.Category != "" {
			l["category"] = f.Category
		}
		add("folder_size_bytes", float64(f.Bytes), l)
		add("folder_file_count", float64(f.Files), l)
	}
	for _, f := range r.LargeFiles {
		add("large_file_bytes", float64(f.Bytes), map[string]string{"path": f.Path})
	}
	for _, c := range r.Cleanup {
		add("cleanup_candidate_bytes", float64(c.Bytes), map[string]string{"path": c.Path, "category": c.Category})
	}
	return out
}

// CollectFolderScan scans, stores the samples in VictoriaMetrics and saves
// the report for /data/disk/scan.
func CollectFolderScan(database *db.VictoriaDB, opts ScanOptions, reportPath string) (ScanReport, error) {
	r := ScanFolders(opts)
	if err := SaveScanReport(reportPath, r); err != nil {
		return r, err
	}
	return r, database.InsertMetricSamples(ScanSamples(r))
}
