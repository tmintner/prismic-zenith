package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

func TestMigrateLegacyFilesRenames(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "zenith_history.db", "db")
	writeFile(t, dir, "zenith_history.db-wal", "wal")
	writeFile(t, dir, "zenith_rl.db", "rl")
	writeFile(t, dir, "zenith_disk_scan.json", "scan")

	migrateLegacyFiles(dir)

	for name, want := range map[string]string{
		"stethos_history.db":     "db",
		"stethos_history.db-wal": "wal",
		"stethos_rl.db":          "rl",
		"stethos_disk_scan.json": "scan",
	} {
		if got := readFile(t, dir, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "zenith_history.db")); !os.IsNotExist(err) {
		t.Errorf("zenith_history.db still exists (err %v)", err)
	}
}

func TestMigrateLegacyFilesNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "zenith_history.db", "old")
	writeFile(t, dir, "zenith_history.db-wal", "old-wal")
	writeFile(t, dir, "stethos_history.db", "new")
	writeFile(t, dir, "zenith_rl.db", "old-rl")

	migrateLegacyFiles(dir)

	if got := readFile(t, dir, "stethos_history.db"); got != "new" {
		t.Errorf("stethos_history.db = %q, want it untouched", got)
	}
	// The old journal must not be attached to the newer database.
	if _, err := os.Stat(filepath.Join(dir, "stethos_history.db-wal")); !os.IsNotExist(err) {
		t.Errorf("old -wal was moved next to the existing database (err %v)", err)
	}
	if got := readFile(t, dir, "stethos_rl.db"); got != "old-rl" {
		t.Errorf("stethos_rl.db = %q, want old-rl", got)
	}
}
