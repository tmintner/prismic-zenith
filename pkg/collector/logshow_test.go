package collector

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"zenith/pkg/db"
)

func logShowLine(i int) string {
	return fmt.Sprintf(`{"timestamp":"2026-11-28 22:43:27.%06d-0600","eventType":"logEvent","messageType":"Error","processID":%d,"processImagePath":"\/usr\/libexec\/p%d","subsystem":"s","category":"c","eventMessage":"message %d","backtrace":{"frames":[]}}`, i, i, i, i)
}

func TestStreamLogShowBatches(t *testing.T) {
	var lines []string
	for i := 0; i < 7; i++ {
		lines = append(lines, logShowLine(i))
	}
	lines = append(lines, "not json", "", `{"count":7,"finished":1}`)
	input := strings.Join(lines, "\n") // no trailing newline on the last line

	var sizes []int
	var got []db.LogEntry
	n, err := streamLogShow(strings.NewReader(input), 3, func(b []db.LogEntry) error {
		sizes = append(sizes, len(b))
		got = append(got, b...) // copy: the slice is reused
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 || len(got) != 7 {
		t.Fatalf("sent %d entries (%d received), want 7", n, len(got))
	}
	if fmt.Sprint(sizes) != "[3 3 1]" {
		t.Errorf("batch sizes %v, want [3 3 1]", sizes)
	}
	for i, e := range got {
		want := db.LogEntry{
			Timestamp:    fmt.Sprintf("2026-11-28 22:43:27.%06d-0600", i),
			ProcessID:    i,
			ProcessName:  fmt.Sprintf("/usr/libexec/p%d", i),
			Subsystem:    "s",
			Category:     "c",
			LogLevel:     "Error",
			EventMessage: fmt.Sprintf("message %d", i),
		}
		if e != want {
			t.Errorf("entry %d = %+v, want %+v", i, e, want)
		}
	}
}

func TestStreamLogShowInsertError(t *testing.T) {
	input := logShowLine(1) + "\n" + logShowLine(2) + "\n" + logShowLine(3) + "\n"
	boom := errors.New("boom")
	calls := 0
	n, err := streamLogShow(strings.NewReader(input), 2, func([]db.LogEntry) error {
		calls++
		return boom
	})
	if !errors.Is(err, boom) || n != 0 || calls != 1 {
		t.Errorf("got n=%d calls=%d err=%v, want n=0 calls=1 err=boom", n, calls, err)
	}
}

func TestStreamLogShowEmpty(t *testing.T) {
	n, err := streamLogShow(strings.NewReader(`{"count":0,"finished":1}`+"\n"), 10, func([]db.LogEntry) error {
		t.Error("insert called for empty output")
		return nil
	})
	if n != 0 || err != nil {
		t.Errorf("got n=%d err=%v", n, err)
	}
}
