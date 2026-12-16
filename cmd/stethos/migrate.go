package main

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// legacyFiles maps the data files written before the project was renamed
// from Zenith to Stethos to their current names. A history database in WAL
// mode has -wal and -shm files that must move with it.
var legacyFiles = map[string]string{
	"zenith_history.db":      "stethos_history.db",
	"zenith_history.db-wal":  "stethos_history.db-wal",
	"zenith_history.db-shm":  "stethos_history.db-shm",
	"zenith_rl.db":           "stethos_rl.db",
	"zenith_srum_state.json": "stethos_srum_state.json",
	"zenith_disk_scan.json":  "stethos_disk_scan.json",
}

// migrateLegacyFiles renames the old zenith_* data files in dir to their
// stethos_* names, so recorded history survives the rename. A file is moved
// only when the new name doesn't exist yet; nothing is overwritten. The
// history database moves as a group (with its -wal/-shm files), and only if
// stethos_history.db is absent, so a database never gets mixed with another
// database's journal.
func migrateLegacyFiles(dir string) {
	exists := func(name string) bool {
		_, err := os.Lstat(filepath.Join(dir, name))
		return err == nil
	}
	historyBlocked := exists("stethos_history.db")
	for oldName, newName := range legacyFiles {
		if !exists(oldName) || exists(newName) {
			continue
		}
		if historyBlocked && strings.HasPrefix(oldName, "zenith_history.db") {
			continue
		}
		err := os.Rename(filepath.Join(dir, oldName), filepath.Join(dir, newName))
		switch {
		case err == nil:
			log.Printf("Renamed %s to %s", oldName, newName)
		case !errors.Is(err, fs.ErrNotExist):
			log.Printf("warning: could not rename %s to %s: %v", oldName, newName, err)
		}
	}
}
