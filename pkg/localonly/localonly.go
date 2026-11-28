// Package localonly restricts an HTTP server to requests from this machine.
//
// Binding to a loopback address already keeps other machines out. Guard adds
// two checks on top of that: the client address must be loopback, and the
// Host header must name this machine (localhost, *.localhost, or a loopback
// IP). The Host check stops DNS rebinding, where a web page in a local browser
// points its own hostname at 127.0.0.1 and reads responses from the server.
package localonly

import (
	"net"
	"net/http"
	"strings"
)

// IsLoopbackHost reports whether host (without port) is "localhost", a name
// under ".localhost", or a loopback IP address.
func IsLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackListen reports whether a listen host (e.g. "127.0.0.1", "::1",
// "localhost") only accepts connections from this machine. An empty host or
// an unspecified address such as "0.0.0.0" listens on all interfaces.
func IsLoopbackListen(host string) bool {
	return host != "" && IsLoopbackHost(host)
}

// Guard wraps next so that only loopback clients using a local Host header
// are served; other requests get 403 Forbidden.
func Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackAddr(r.RemoteAddr) || !IsLoopbackHost(hostOnly(r.Host)) {
			http.Error(w, "zenith-server only accepts requests from this machine (listen_address is a loopback address)", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackAddr(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hostOnly(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return hostport
}
