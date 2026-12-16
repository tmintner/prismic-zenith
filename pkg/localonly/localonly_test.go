package localonly

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsLoopbackListen(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1":       true,
		"127.0.0.2":       true,
		"::1":             true,
		"[::1]":           true,
		"localhost":       true,
		"":                false,
		"0.0.0.0":         false,
		"::":              false,
		"192.168.1.5":     false,
		"windows11.local": false,
	} {
		if got := IsLoopbackListen(host); got != want {
			t.Errorf("IsLoopbackListen(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestGuard(t *testing.T) {
	h := Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	cases := []struct {
		remote, host string
		want         int
	}{
		{"127.0.0.1:50000", "localhost:8080", 200},
		{"127.0.0.1:50000", "127.0.0.1:8080", 200},
		{"[::1]:50000", "[::1]:8080", 200},
		{"127.0.0.1:50000", "stethos.localhost:8080", 200},
		{"127.0.0.1:50000", "LOCALHOST", 200},
		{"192.168.1.20:50000", "localhost:8080", 403},     // non-local client
		{"127.0.0.1:50000", "evil.example.com:8080", 403}, // DNS rebinding
		{"127.0.0.1:50000", "192.168.1.5:8080", 403},
		{"127.0.0.1:50000", "", 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/health", nil)
		r.RemoteAddr = c.remote
		r.Host = c.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("remote %s host %q: status %d, want %d", c.remote, c.host, w.Code, c.want)
		}
	}
}
