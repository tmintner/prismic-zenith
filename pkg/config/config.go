package config

import (
	"encoding/json"
	"os"
	"runtime"
)

type Config struct {
	ServerHost string `json:"server_host"`
	// ListenAddress is the interface zenith-server and the VictoriaMetrics/
	// VictoriaLogs processes it starts listen on. The default 127.0.0.1 only
	// accepts requests from this machine; "0.0.0.0" listens on all interfaces.
	ListenAddress   string `json:"listen_address"`
	ServerPort      int    `json:"server_port"`
	MetricsHost     string `json:"metrics_host"`
	MetricsPort     int    `json:"metrics_port"`
	LogsHost        string `json:"logs_host"`
	LogsPort        int    `json:"logs_port"`
	OllamaHost      string `json:"ollama_host"`
	OllamaPort      int    `json:"ollama_port"`
	MetricsBin      string `json:"metrics_bin"`
	LogsBin         string `json:"logs_bin"`
	MetricsData     string `json:"metrics_data"`
	LogsData        string `json:"logs_data"`
	LLMProvider     string `json:"llm_provider"`
	OllamaModel     string `json:"ollama_model"`
	LlamaCppHost    string `json:"llamacpp_host"`
	LlamaCppPort    int    `json:"llamacpp_port"`
	LlamaCppBin     string `json:"llamacpp_bin"`
	LlamaCppModel   string `json:"llamacpp_model"`
	CollectInterval string `json:"collect_interval"`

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
	metricsBin := "/opt/homebrew/bin/victoria-metrics"
	logsBin := "/opt/homebrew/bin/victoria-logs"
	llamaBin := "llama-server"
	if runtime.GOOS == "windows" {
		metricsBin = "victoria-metrics.exe"
		logsBin = "victoria-logs.exe"
		llamaBin = "llama-server.exe"
	}

	cfg := &Config{
		ServerHost:      "localhost",
		ListenAddress:   "127.0.0.1",
		ServerPort:      8080,
		MetricsHost:     "localhost",
		MetricsPort:     8428,
		LogsHost:        "localhost",
		LogsPort:        9428,
		OllamaHost:      "localhost",
		OllamaPort:      11434,
		MetricsBin:      metricsBin,
		LogsBin:         logsBin,
		MetricsData:     "./vm-data",
		LogsData:        "./vlogs-data",
		LLMProvider:     "llamacpp",
		OllamaModel:     "qwen2.5-coder:7b",
		LlamaCppHost:    "localhost",
		LlamaCppPort:    8081,
		LlamaCppBin:     llamaBin,
		LlamaCppModel:   "./models/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
		CollectInterval: "5m",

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
