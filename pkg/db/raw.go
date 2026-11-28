package db

import (
	"fmt"
	"io"
	"net/url"
)

// maxRawResponse caps how much of a VictoriaMetrics/VictoriaLogs response is
// relayed by the raw data API, so a broad query cannot exhaust memory.
const maxRawResponse = 20 << 20 // 20 MiB

// RawResponse is an unmodified response from VictoriaMetrics or VictoriaLogs.
type RawResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
	Truncated   bool
}

// RawMetricsGet sends a GET request to a VictoriaMetrics read endpoint
// (e.g. "/api/v1/query") and returns the response as-is.
func (v *VictoriaDB) RawMetricsGet(path string, params url.Values) (*RawResponse, error) {
	return v.rawGet(v.MetricsURL, path, params)
}

// RawLogsGet sends a GET request to a VictoriaLogs read endpoint
// (e.g. "/select/logsql/query") and returns the response as-is.
func (v *VictoriaDB) RawLogsGet(path string, params url.Values) (*RawResponse, error) {
	return v.rawGet(v.LogsURL, path, params)
}

func (v *VictoriaDB) rawGet(base, path string, params url.Values) (*RawResponse, error) {
	u, err := url.Parse(base + path)
	if err != nil {
		return nil, err
	}
	u.RawQuery = params.Encode()

	resp, err := v.Client.Get(u.String())
	if err != nil {
		return nil, fmt.Errorf("request to %s failed: %w", path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponse+1))
	if err != nil {
		return nil, err
	}
	truncated := len(body) > maxRawResponse
	if truncated {
		body = body[:maxRawResponse]
	}
	return &RawResponse{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        body,
		Truncated:   truncated,
	}, nil
}
