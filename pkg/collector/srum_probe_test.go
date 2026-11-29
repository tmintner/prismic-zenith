package collector

import (
	"strings"
	"testing"
	"time"
)

func TestSrumProbeReportEmpty(t *testing.T) {
	lines := srumProbeReport(12, 0, nil)
	if len(lines) != 1 || !strings.Contains(lines[0], "12 extension keys, no RecordSets") {
		t.Fatalf("got %q", lines)
	}
}

func TestSrumProbeReportSortedAndStable(t *testing.T) {
	vals := []srumRegistryValue{
		{Key: `{D10CA2FE}\RecordSets\1`, Name: "Data", Type: 3, Size: 4096},
		{Key: `{D10CA2FE}\RecordSets`, Name: "RecordSetCount", Type: 4, Size: 4},
		{Key: `{D10CA2FE}\RecordSets\1`, Name: "", Type: 99, Size: 0},
	}
	a := srumProbeReport(3, 2, vals)
	want := []string{
		"srum registry probe: 3 extension keys, 2 RecordSets keys, 3 values",
		`srum registry probe:   {D10CA2FE}\RecordSets : RecordSetCount REG_DWORD, 4 bytes`,
		`srum registry probe:   {D10CA2FE}\RecordSets\1 : (default) type 99, 0 bytes`,
		`srum registry probe:   {D10CA2FE}\RecordSets\1 : Data REG_BINARY, 4096 bytes`,
	}
	if strings.Join(a, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(a, "\n"))
	}
	// Input order must not change the report (it is compared between runs).
	b := srumProbeReport(3, 2, []srumRegistryValue{vals[2], vals[0], vals[1]})
	if srumProbeSignature(a) != srumProbeSignature(b) {
		t.Fatal("report depends on input order")
	}
	if vals[0].Name != "Data" {
		t.Fatal("input slice was reordered")
	}
}

func TestSrumDbNeedsRead(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	mod := now.Add(-30 * time.Minute)
	read := srumState{LastRead: now.Add(-5 * time.Minute), LastFileModTime: mod}

	cases := []struct {
		name string
		st   srumState
		mod  time.Time
		want bool
	}{
		{"never read", srumState{}, mod, true},
		{"mod time unknown", read, time.Time{}, true},
		{"file changed", read, now.Add(-time.Minute), true},
		{"unchanged, read recently", read, mod, false},
		{"unchanged, hourly read due", srumState{LastRead: now.Add(-time.Hour), LastFileModTime: mod}, mod, true},
	}
	for _, c := range cases {
		if got := srumDbNeedsRead(c.st, c.mod, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSrumStateKeepsReadFields(t *testing.T) {
	path := t.TempDir() + "/state.json"
	ts := time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC)
	st := srumState{LastTimestamp: ts, LastRead: ts.Add(time.Hour), LastFileModTime: ts.Add(30 * time.Minute)}
	if err := saveSrumState(path, st); err != nil {
		t.Fatal(err)
	}
	got := loadSrumState(path)
	if !got.LastTimestamp.Equal(st.LastTimestamp) || !got.LastRead.Equal(st.LastRead) || !got.LastFileModTime.Equal(st.LastFileModTime) {
		t.Fatalf("got %+v", got)
	}
}
