package collector

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"zenith/pkg/db"
)

// TestCollectLogsDarwin runs the real `log show` and checks what would be sent
// to VictoriaLogs.
func TestCollectLogsDarwin(t *testing.T) {
	var lines, withLevel int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/insert/jsonline" || q.Get("_msg_field") != "eventMessage" || q.Get("_time_field") != "timestamp" {
			t.Errorf("unexpected request %s", r.URL)
		}
		dec := json.NewDecoder(r.Body)
		for {
			var e db.LogEntry
			if err := dec.Decode(&e); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			lines++
			if _, err := time.Parse(time.RFC3339Nano, e.Timestamp); err != nil {
				t.Errorf("timestamp %q is not RFC 3339: %v", e.Timestamp, err)
			}
			if e.LogLevel != "" { // signpost/activity events have none
				withLevel++
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	if err := CollectLogs(db.NewVictoriaDB(server.URL, server.URL), "1m"); err != nil {
		t.Fatalf("CollectLogs failed: %v", err)
	}
	if lines > 0 && withLevel == 0 {
		t.Error("no entry has a messageType")
	}
	t.Logf("sent %d log lines, %d with a messageType", lines, withLevel)
}
