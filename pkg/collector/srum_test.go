package collector

import (
	"encoding/hex"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Velocidex/ordereddict"
)

func utf16Hex(s string) string {
	u := utf16.Encode([]rune(s + "\x00"))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return hex.EncodeToString(b)
}

func TestParseBinarySID(t *testing.T) {
	// S-1-5-21-1004336348-1177238915-682003330-1001
	b, _ := hex.DecodeString("010500000000000515000000dcf4dc3b833d2b46828ba628e9030000")
	got, ok := parseBinarySID(b)
	if !ok || got != "S-1-5-21-1004336348-1177238915-682003330-1001" {
		t.Fatalf("got %q, %v", got, ok)
	}
	// S-1-5-18 (LocalSystem)
	b, _ = hex.DecodeString("010100000000000512000000")
	if got, ok := parseBinarySID(b); !ok || got != "S-1-5-18" {
		t.Fatalf("got %q, %v", got, ok)
	}
	if _, ok := parseBinarySID([]byte{1, 5, 0}); ok {
		t.Fatal("truncated SID accepted")
	}
}

func TestParseSrumIdMapRow(t *testing.T) {
	app := ordereddict.NewDict().
		Set("IdType", uint8(0)).Set("IdIndex", int32(7)).
		Set("IdBlob", utf16Hex(`\Device\HarddiskVolume3\Windows\explorer.exe`))
	e, ok := parseSrumIdMapRow(app)
	if !ok || e.IsUser || e.ID != 7 || e.Value != "/Device/HarddiskVolume3/Windows/explorer.exe" {
		t.Fatalf("app row: %+v %v", e, ok)
	}

	svc := ordereddict.NewDict().
		Set("IdType", uint8(1)).Set("IdIndex", int32(8)).Set("IdBlob", utf16Hex("DiagTrack"))
	e, ok = parseSrumIdMapRow(svc)
	if !ok || e.IsUser || e.Value != "DiagTrack" {
		t.Fatalf("service row must be an app, got %+v %v", e, ok)
	}

	user := ordereddict.NewDict().
		Set("IdType", uint8(3)).Set("IdIndex", int32(9)).Set("IdBlob", "010100000000000512000000")
	e, ok = parseSrumIdMapRow(user)
	if !ok || !e.IsUser || e.Value != "S-1-5-18" {
		t.Fatalf("user row: %+v %v", e, ok)
	}
}

func TestParseSrumUsageRowAndSamples(t *testing.T) {
	ts := time.Date(2026, 11, 27, 14, 0, 0, 0, time.UTC)
	row := ordereddict.NewDict().
		Set("TimeStamp", ts).Set("AppId", int32(7)).Set("UserId", int32(9)).
		Set("ForegroundCycleTime", uint64(100)).Set("BackgroundCycleTime", uint64(50)).
		Set("ForegroundBytesRead", uint64(1000)).Set("BackgroundBytesRead", uint64(24)).
		Set("ForegroundBytesWritten", uint64(10)).Set("BackgroundBytesWritten", uint64(5))
	u, ok := parseSrumUsageRow(row)
	if !ok || u.BytesRead != 1024 || u.BytesWritten != 15 || u.FgCycleTime != 100 || u.BgCycleTime != 50 {
		t.Fatalf("usage: %+v %v", u, ok)
	}

	u.App, u.User = "explorer.exe", "alice"
	samples := buildSrumSamples([]srumUsage{u, u}) // duplicate rows are summed
	if len(samples) != 5 {
		t.Fatalf("got %d samples", len(samples))
	}
	want := map[string]float64{
		"srum_app_cycle_time_total":            300,
		"srum_app_foreground_cycle_time_total": 200,
		"srum_app_background_cycle_time_total": 100,
		"srum_app_bytes_read_total":            2048,
		"srum_app_bytes_written_total":         30,
	}
	for _, s := range samples {
		if s.Value != want[s.Name] {
			t.Errorf("%s = %v, want %v", s.Name, s.Value, want[s.Name])
		}
		if !s.Time.Equal(ts) || s.Labels["source"] != "srum" || s.Labels["app_name"] != "explorer.exe" {
			t.Errorf("bad sample %+v", s)
		}
	}

	if _, ok := parseSrumUsageRow(ordereddict.NewDict().Set("AppId", int32(1))); ok {
		t.Fatal("row without timestamp accepted")
	}
}

func TestSrumStateRoundTrip(t *testing.T) {
	path := t.TempDir() + "/state.json"
	if !loadSrumState(path).LastTimestamp.IsZero() {
		t.Fatal("missing file should give zero state")
	}
	ts := time.Date(2026, 11, 27, 14, 0, 0, 0, time.UTC)
	if err := saveSrumState(path, srumState{LastTimestamp: ts}); err != nil {
		t.Fatal(err)
	}
	if got := loadSrumState(path).LastTimestamp; !got.Equal(ts) {
		t.Fatalf("got %v", got)
	}
}
