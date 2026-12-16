package collector

// Platform-independent helpers for the SRUM registry probe and for deciding
// when SRUDB.dat needs to be re-read.
//
// Older Windows (8 and early 10) cached SRUM records under
// HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SRUM\Extensions\{GUID}\RecordSets
// before flushing them to SRUDB.dat. Current Windows 10/11 reportedly keeps
// pending records in memory instead, and no public source documents the
// layout of the cached values, so Stethos does not decode them. The probe in
// srum_probe_windows.go only logs what it finds there (value names, types
// and sizes) so the format can be studied on a real machine.

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// srumRegistryValue describes one registry value found under a RecordSets key.
type srumRegistryValue struct {
	Key  string // path below the SRUM\Extensions key, e.g. `{GUID}\RecordSets\0`
	Name string // value name ("" is the default value)
	Type uint32 // registry value type (REG_BINARY = 3, REG_DWORD = 4, ...)
	Size int    // data size in bytes
}

var registryTypeNames = map[uint32]string{
	0: "REG_NONE", 1: "REG_SZ", 2: "REG_EXPAND_SZ", 3: "REG_BINARY", 4: "REG_DWORD",
	5: "REG_DWORD_BIG_ENDIAN", 6: "REG_LINK", 7: "REG_MULTI_SZ", 11: "REG_QWORD",
}

func registryTypeName(t uint32) string {
	if n, ok := registryTypeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("type %d", t)
}

// srumProbeReport turns probe results into log lines, sorted so that the
// same registry contents always give the same report. extensions is the
// number of extension keys scanned, recordSetKeys the number of RecordSets
// keys (including subkeys) found.
func srumProbeReport(extensions, recordSetKeys int, values []srumRegistryValue) []string {
	if recordSetKeys == 0 {
		return []string{fmt.Sprintf("srum registry probe: %d extension keys, no RecordSets keys (pending SRUM data is not staged in the registry here)", extensions)}
	}
	sorted := append([]srumRegistryValue(nil), values...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Key != sorted[j].Key {
			return sorted[i].Key < sorted[j].Key
		}
		return sorted[i].Name < sorted[j].Name
	})
	lines := []string{fmt.Sprintf("srum registry probe: %d extension keys, %d RecordSets keys, %d values", extensions, recordSetKeys, len(sorted))}
	for _, v := range sorted {
		name := v.Name
		if name == "" {
			name = "(default)"
		}
		lines = append(lines, fmt.Sprintf("srum registry probe:   %s : %s %s, %d bytes", v.Key, name, registryTypeName(v.Type), v.Size))
	}
	return lines
}

// srumProbeSignature identifies a probe result, so the server only logs the
// report when the registry contents change instead of every interval.
func srumProbeSignature(lines []string) string {
	return strings.Join(lines, "\n")
}

// srumDbFullReadInterval bounds how long SRUDB.dat can go unread. The file's
// modification time is used to skip the VSS copy when nothing changed, but
// ESE does not always update it promptly, so a full read still happens at
// least this often (the old hourly schedule).
const srumDbFullReadInterval = time.Hour

// srumDbNeedsRead reports whether SRUDB.dat should be copied and parsed now.
// modTime is the live file's modification time (zero if it couldn't be read).
func srumDbNeedsRead(st srumState, modTime, now time.Time) bool {
	if st.LastRead.IsZero() || modTime.IsZero() {
		return true
	}
	if !modTime.Equal(st.LastFileModTime) {
		return true
	}
	return now.Sub(st.LastRead) >= srumDbFullReadInterval
}
