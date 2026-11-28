package collector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shirou/gopsutil/v4/disk"
)

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Random-ish content so allocated size matches (no sparse/compressed files).
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*31 + 7)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanFolders(t *testing.T) {
	root := t.TempDir()
	const mb = 1 << 20
	writeFile(t, filepath.Join(root, "big", "a.bin"), 3*mb)
	writeFile(t, filepath.Join(root, "big", "nested", "b.bin"), 2*mb)
	writeFile(t, filepath.Join(root, "small", "c.txt"), 10)
	writeFile(t, filepath.Join(root, "proj", "app", "node_modules", "dep", "index.js"), 1*mb)
	writeFile(t, filepath.Join(root, "proj", "app", "node_modules", "dep", "node_modules", "inner.js"), 1*mb)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "big"), filepath.Join(root, "link-to-big")); err != nil {
			t.Fatal(err)
		}
	}

	r := ScanFolders(ScanOptions{Roots: []string{root}, MaxDepth: 2, TopFolders: 10, TopFiles: 5, MinFileBytes: 2 * mb})

	if len(r.Roots) != 1 || r.Roots[0].Files != 5 || r.Roots[0].Errors != 0 {
		t.Fatalf("root summary = %+v, want 5 files and no errors (symlink must not be followed)", r.Roots)
	}
	if r.Roots[0].Bytes < 7*mb {
		t.Errorf("root bytes = %d, want at least 7 MiB", r.Roots[0].Bytes)
	}

	byPath := map[string]FolderEntry{}
	for _, f := range r.Folders {
		byPath[f.Path] = f
		if f.Depth < 1 || f.Depth > 2 {
			t.Errorf("folder %s has depth %d, want 1..2", f.Path, f.Depth)
		}
	}
	big := byPath[filepath.Join(root, "big")]
	if big.Files != 2 || big.Bytes < 5*mb {
		t.Errorf("big = %+v, want 2 files and at least 5 MiB", big)
	}
	if r.Folders[0].Path != filepath.Join(root, "big") {
		t.Errorf("largest folder = %s, want big", r.Folders[0].Path)
	}
	if _, ok := byPath[filepath.Join(root, "proj", "app", "node_modules")]; ok {
		t.Error("depth-3 folder listed with MaxDepth 2")
	}

	// Large files: only a.bin (3 MiB) and b.bin (2 MiB), largest first.
	if len(r.LargeFiles) != 2 || !strings.HasSuffix(r.LargeFiles[0].Path, "a.bin") {
		t.Errorf("large files = %+v, want a.bin then b.bin", r.LargeFiles)
	}

	// node_modules below MaxDepth is still found, but under minCleanupBytes it
	// is not reported; the nested node_modules is never reported separately.
	for _, c := range r.Cleanup {
		t.Errorf("unexpected cleanup candidate %+v (all are under 50 MiB)", c)
	}
}

func TestScanFoldersCleanupCandidates(t *testing.T) {
	root := t.TempDir()
	nm := filepath.Join(root, "app", "node_modules")
	writeFile(t, filepath.Join(nm, "x", "big.js"), minCleanupBytes)
	writeFile(t, filepath.Join(nm, "x", "node_modules", "y.js"), 1<<20)

	r := ScanFolders(ScanOptions{Roots: []string{root}, MaxDepth: 1})
	if len(r.Cleanup) != 1 {
		t.Fatalf("cleanup = %+v, want exactly the outer node_modules", r.Cleanup)
	}
	c := r.Cleanup[0]
	if c.Path != nm || c.Category != "node_modules" || c.Files != 2 || c.Hint == "" {
		t.Errorf("candidate = %+v", c)
	}
}

func TestClassifyHomePaths(t *testing.T) {
	home := filepath.FromSlash("/Users/me")
	cases := map[string]string{
		"/Users/me/Library/Caches":                      "app-caches",
		"/Users/me/library/caches":                      "app-caches",
		"/Users/me/.Trash":                              "trash",
		"/Users/me/Library/Developer/Xcode/DerivedData": "xcode-derived-data",
		"/Users/me/code/site/node_modules":              "node_modules",
		"/Users/me/Documents":                           "",
		"/Users/other/Library/Caches":                   "",
	}
	for p, want := range cases {
		r, ok := classify(filepath.FromSlash(p), home)
		if got := r.category; got != want || ok != (want != "") {
			t.Errorf("classify(%s) = %q, %v; want %q", p, got, ok, want)
		}
	}
}

func TestScanFoldersMissingRoot(t *testing.T) {
	r := ScanFolders(ScanOptions{Roots: []string{filepath.Join(t.TempDir(), "missing")}})
	if len(r.Roots) != 1 || r.Roots[0].Errors != 1 {
		t.Errorf("roots = %+v, want one root with an error", r.Roots)
	}
	if r.Folders == nil || r.LargeFiles == nil || r.Cleanup == nil {
		t.Error("empty lists should be [] not null in JSON")
	}
}

func TestSaveScanReportAndSamples(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "d", "f"), 4096)
	r := ScanFolders(ScanOptions{Roots: []string{root}, MinFileBytes: 1})
	path := filepath.Join(t.TempDir(), "scan.json")
	if err := SaveScanReport(path, r); err != nil {
		t.Fatal(err)
	}
	var back ScanReport
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &back); err != nil || len(back.Folders) != 1 {
		t.Fatalf("round trip: %v, %+v", err, back)
	}

	names := map[string]int{}
	for _, s := range ScanSamples(r) {
		names[s.Name]++
		if !s.Time.Equal(r.FinishedAt) {
			t.Errorf("%s stamped %v, want scan finish time", s.Name, s.Time)
		}
	}
	for _, n := range []string{"disk_scan_bytes", "disk_scan_files", "disk_scan_errors", "disk_scan_duration_seconds", "folder_size_bytes", "folder_file_count", "large_file_bytes"} {
		if names[n] == 0 {
			t.Errorf("no %s sample", n)
		}
	}
}

func TestIncludeVolume(t *testing.T) {
	cases := []struct {
		mount, fstype string
		want          bool
	}{
		{"/", "apfs", true},
		{"/System/Volumes/Data", "apfs", true},
		{"/System/Volumes/VM", "apfs", false},
		{"/System/Volumes/Preboot", "apfs", false},
		{"/dev", "devfs", false},
		{"/Volumes/External", "exfat", true},
		{`C:\`, "NTFS", true},
	}
	for _, c := range cases {
		if got := includeVolume(disk.PartitionStat{Mountpoint: c.mount, Fstype: c.fstype}); got != c.want {
			t.Errorf("includeVolume(%s, %s) = %v, want %v", c.mount, c.fstype, got, c.want)
		}
	}
}
