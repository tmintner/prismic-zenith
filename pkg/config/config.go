package config

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ServerHost string `json:"server_host"`
	// ListenAddress is the interface zenith-server listens on. The default
	// 127.0.0.1 only accepts requests from this machine; "0.0.0.0" listens on
	// all interfaces.
	ListenAddress   string `json:"listen_address"`
	ServerPort      int    `json:"server_port"`
	OllamaHost      string `json:"ollama_host"`
	OllamaPort      int    `json:"ollama_port"`
	LLMProvider     string `json:"llm_provider"`
	OllamaModel     string `json:"ollama_model"`
	LlamaCppHost    string `json:"llamacpp_host"`
	LlamaCppPort    int    `json:"llamacpp_port"`
	LlamaCppBin     string `json:"llamacpp_bin"`
	LlamaCppModel   string `json:"llamacpp_model"`
	CollectInterval string `json:"collect_interval"`

	// HistoryDB is the SQLite file for recorded metrics. HistoryRetention is
	// how long samples are kept (a duration such as "720h"; "d" is allowed,
	// e.g. "30d").
	HistoryDB        string `json:"history_db"`
	HistoryRetention string `json:"history_retention"`

	// Folder size scan (largest folders/files and cleanup candidates).
	// DiskScanInterval is a duration such as "6h", or "off" to disable.
	// An empty DiskScanPaths scans the user's home folder.
	DiskScanInterval  string   `json:"disk_scan_interval"`
	DiskScanPaths     []string `json:"disk_scan_paths"`
	DiskScanDepth     int      `json:"disk_scan_depth"`
	DiskScanTop       int      `json:"disk_scan_top"`
	DiskScanMinFileMB int      `json:"disk_scan_min_file_mb"`
	GeminiAPIKey      string   `json:"gemini_api_key"`

	// Claude (Anthropic) provider settings, used when llm_provider is "claude".
	ClaudeAPIKey          string `json:"claude_api_key"`
	ClaudeModel           string `json:"claude_model"`
	ClaudeBaseURL         string `json:"claude_base_url"`
	ClaudeRefusalFallback bool   `json:"claude_refusal_fallback"`
}

func LoadConfig(path string) (*Config, error) {
	// Defaults based on OS
	llamaBin := "llama-server"
	if runtime.GOOS == "windows" {
		llamaBin = "llama-server.exe"
	}

	cfg := &Config{
		ServerHost:      "localhost",
		ListenAddress:   "127.0.0.1",
		ServerPort:      8080,
		OllamaHost:      "localhost",
		OllamaPort:      11434,
		LLMProvider:     "none",
		OllamaModel:     "qwen2.5-coder:7b",
		LlamaCppHost:    "localhost",
		LlamaCppPort:    8081,
		LlamaCppBin:     llamaBin,
		LlamaCppModel:   "./models/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
		CollectInterval: "5m",

		HistoryDB:        "zenith_history.db",
		HistoryRetention: "30d",

		DiskScanInterval:  "6h",
		DiskScanDepth:     3,
		DiskScanTop:       100,
		DiskScanMinFileMB: 256,

		ClaudeModel:           "claude-sonnet-5-5",
		ClaudeRefusalFallback: true,
	}

	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil // Return defaults if file doesn't exist
		}
		return nil, err
	}
	defer file.Close()

	if err := json.NewDecoder(file).Decode(cfg); err != nil {
		return nil, err
	}

	return cfg, nil
}

// ParseDuration accepts Go durations plus a "d" (day) unit, e.g. 7d or 1d12h.
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "-")
	if i := strings.Index(s, "d"); i > 0 {
		days, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		rest := time.Duration(0)
		if s[i+1:] != "" {
			if rest, err = time.ParseDuration(s[i+1:]); err != nil {
				return 0, fmt.Errorf("invalid duration %q", s)
			}
		}
		return time.Duration(days*24*float64(time.Hour)) + rest, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (use e.g. 30m, 2h, 7d)", s)
	}
	return d, nil
}
