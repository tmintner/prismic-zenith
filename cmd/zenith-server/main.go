package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"zenith/pkg/claude"
	"zenith/pkg/collector"
	"zenith/pkg/config"
	"zenith/pkg/dataapi"
	"zenith/pkg/db"
	"zenith/pkg/gemini"
	"zenith/pkg/llamacpp"
	"zenith/pkg/llm"
	"zenith/pkg/localonly"
	"zenith/pkg/ollama"
	"zenith/pkg/rl"
)

type QueryRequest struct {
	Query string `json:"query"`
}

type QueryResponse struct {
	InteractionID int64  `json:"interaction_id,omitempty"`
	Answer        string `json:"answer"`
	Error         string `json:"error,omitempty"`
}

func main() {
	// Load config first
	cfg, err := config.LoadConfig("config.json")
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	port := flag.Int("port", cfg.ServerPort, "HTTP server port")
	listen := flag.String("listen", cfg.ListenAddress, "Interface for the server and its databases: 127.0.0.1 = this machine only, 0.0.0.0 = all interfaces")
	collectInterval := flag.String("interval", cfg.CollectInterval, "Collection interval (e.g., 5m, 1h)")
	diskScanInterval := flag.String("disk-scan-interval", cfg.DiskScanInterval, "Folder size scan interval (e.g., 6h), or off")
	metricsURL := flag.String("metrics-url", fmt.Sprintf("http://%s:%d", cfg.MetricsHost, cfg.MetricsPort), "VictoriaMetrics URL")
	logsURL := flag.String("logs-url", fmt.Sprintf("http://%s:%d", cfg.LogsHost, cfg.LogsPort), "VictoriaLogs URL")

	// Default paths based on OS
	defaultMetricsBin := cfg.MetricsBin
	defaultLogsBin := cfg.LogsBin
	defaultLlamaBin := cfg.LlamaCppBin
	if runtime.GOOS == "windows" {
		if !strings.HasSuffix(defaultMetricsBin, ".exe") {
			defaultMetricsBin = "victoria-metrics.exe"
		}
		if !strings.HasSuffix(defaultLogsBin, ".exe") {
			defaultLogsBin = "victoria-logs.exe"
		}
		if !strings.HasSuffix(defaultLlamaBin, ".exe") {
			defaultLlamaBin = "llama-server.exe"
		}
	}

	metricsBin := flag.String("metrics-bin", defaultMetricsBin, "Path to victoria-metrics binary")
	logsBin := flag.String("logs-bin", defaultLogsBin, "Path to victoria-logs binary")
	metricsData := flag.String("metrics-data", cfg.MetricsData, "Path to VictoriaMetrics data")
	logsData := flag.String("logs-data", cfg.LogsData, "Path to VictoriaLogs data")
	llamaBin := flag.String("llama-bin", defaultLlamaBin, "Path to llama-server binary")
	llamaModel := flag.String("llama-model", cfg.LlamaCppModel, "Path to downloaded .gguf model for llama.cpp")

	// Gemini key: GEMINI_API_KEY env var takes precedence over config.json.
	// No key is ever compiled into the binary.
	defaultKey := os.Getenv("GEMINI_API_KEY")
	if defaultKey == "" {
		defaultKey = cfg.GeminiAPIKey
	}

	// Claude key: ANTHROPIC_API_KEY env var takes precedence over config.json.
	defaultClaudeKey := os.Getenv("ANTHROPIC_API_KEY")
	if defaultClaudeKey == "" {
		defaultClaudeKey = cfg.ClaudeAPIKey
	}

	provider := flag.String("provider", cfg.LLMProvider, "LLM Provider (gemini, claude, ollama, llamacpp, or none to run without an LLM)")
	modelName := flag.String("model", cfg.OllamaModel, "Model name for ollama local provider")
	apiKey := flag.String("key", defaultKey, "Gemini API Key")
	claudeKey := flag.String("claude-key", defaultClaudeKey, "Anthropic API Key for the claude provider")
	claudeModel := flag.String("claude-model", cfg.ClaudeModel, "Claude model ID for the claude provider")
	claudeBaseURL := flag.String("claude-base-url", cfg.ClaudeBaseURL, "Optional Anthropic API base URL override (e.g. a gateway)")
	flag.Parse()
	*listen = strings.Trim(*listen, "[]") // accept "[::1]" as well as "::1"

	// Validate the provider before starting any child process: log.Fatal skips
	// deferred cleanup, so failing later would leave the databases running.
	switch *provider {
	case "gemini", "claude", "ollama", "llamacpp", "none":
	default:
		log.Fatalf("Unknown provider %q: use gemini, claude, ollama, llamacpp or none", *provider)
	}
	if *provider == "gemini" && *apiKey == "" {
		log.Fatal("Gemini API key is required")
	}
	if *provider == "claude" && *claudeKey == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		log.Fatal("Claude API key is required: set ANTHROPIC_API_KEY, claude_api_key in config.json, or -claude-key")
	}

	// Extract ports from URLs to start databases on the correct ports
	metricsPort := extractPort(*metricsURL, cfg.MetricsPort)
	logsPort := extractPort(*logsURL, cfg.LogsPort)

	// Start VictoriaMetrics and VictoriaLogs
	metricsCmd := startProcess(*metricsBin, "-storageDataPath", *metricsData, "-httpListenAddr", net.JoinHostPort(*listen, strconv.Itoa(metricsPort)))
	defer stopProcess(metricsCmd)

	logsCmd := startProcess(*logsBin, "-storageDataPath", *logsData, "-httpListenAddr", net.JoinHostPort(*listen, strconv.Itoa(logsPort)))
	defer stopProcess(logsCmd)

	// Wait a moment for databases to start
	time.Sleep(2 * time.Second)

	database := db.NewVictoriaDB(*metricsURL, *logsURL)
	log.Printf("Using VictoriaMetrics at %s", *metricsURL)
	log.Printf("Using VictoriaLogs at %s", *logsURL)

	// Initialize LLM Provider
	var llmProvider llm.Provider
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	log.Printf("Initializing LLM Provider: %s", *provider)
	switch *provider {
	case "gemini":
		client, err := gemini.NewClient(ctx, *apiKey)
		if err != nil {
			log.Fatalf("failed to create gemini client: %v", err)
		}
		llmProvider = client
		log.Println("Using Gemini Provider")
	case "claude":
		client := claude.NewClient(ctx, claude.Config{
			APIKey:          *claudeKey,
			BaseURL:         *claudeBaseURL,
			Model:           *claudeModel,
			RefusalFallback: cfg.ClaudeRefusalFallback,
		})
		llmProvider = client
		log.Printf("Using Claude Provider (Model: %s)", client.Model())
	case "ollama":
		ollamaURL := fmt.Sprintf("http://%s:%d", cfg.OllamaHost, cfg.OllamaPort)
		llmProvider = ollama.NewClient(ollamaURL, *modelName)
		log.Printf("Using Ollama Provider at %s (Model: %s)", ollamaURL, *modelName)
	case "llamacpp":
		log.Printf("Configured Llama.cpp Model: %s", *llamaModel)
		// Auto-download model if missing
		if err := llamacpp.EnsureModel(*llamaModel); err != nil {
			log.Fatalf("failed to ensure llama model: %v", err)
		}

		// Start llama-server process
		llamaURL := fmt.Sprintf("http://%s:%d", cfg.LlamaCppHost, cfg.LlamaCppPort)
		log.Printf("Starting llama-server at %s with binary %s", llamaURL, *llamaBin)
		llamaCmd := startProcess(*llamaBin, "-m", *llamaModel, "--host", cfg.LlamaCppHost, "--port", fmt.Sprintf("%d", cfg.LlamaCppPort))
		defer stopProcess(llamaCmd)

		// Wait a moment for server to start
		time.Sleep(2 * time.Second)

		llmProvider = llamacpp.NewClient(llamaURL)
		log.Printf("Using Llama.cpp Provider at %s", llamaURL)
	case "none":
		// No LLM: collection, /health, /feedback and the read-only /data API
		// (used by the Claude Code skill) all work; /query and /recommend
		// return 503.
		log.Println("No LLM provider: /query and /recommend are disabled; /data and the Claude Code skill still work")
	default:
		log.Fatalf("Unknown provider: %s", *provider)
	}

	// Initialize RL Database
	rlDB, err := rl.InitDB("zenith_rl.db")
	if err != nil {
		log.Fatalf("failed to init RL database: %v", err)
	}
	defer rlDB.Close()

	// Start Background Collection
	go startScheduler(database, *collectInterval)
	go startDiskScanner(database, *diskScanInterval, collector.ScanOptions{
		Roots:        cfg.DiskScanPaths,
		MaxDepth:     cfg.DiskScanDepth,
		TopFolders:   cfg.DiskScanTop,
		TopFiles:     50,
		MinFileBytes: int64(cfg.DiskScanMinFileMB) << 20,
		Timeout:      30 * time.Minute,
	})

	// Start HTTP Server
	var handler http.Handler = http.DefaultServeMux
	localOnly := localonly.IsLoopbackListen(*listen)
	if localOnly {
		// Also reject non-local Host headers (DNS rebinding from a browser).
		handler = localonly.Guard(handler)
	}
	server := &http.Server{Addr: net.JoinHostPort(*listen, strconv.Itoa(*port)), Handler: handler}
	http.HandleFunc("/query", func(w http.ResponseWriter, r *http.Request) {
		if requireLLM(w, llmProvider) {
			handleQuery(w, r, database, llmProvider, rlDB)
		}
	})
	http.HandleFunc("/recommend", func(w http.ResponseWriter, r *http.Request) {
		if requireLLM(w, llmProvider) {
			handleRecommend(w, r, database, llmProvider, rlDB)
		}
	})
	http.HandleFunc("/feedback", func(w http.ResponseWriter, r *http.Request) {
		handleFeedback(w, r, rlDB)
	})
	http.HandleFunc("/health", handleHealth)
	dataapi.Register(http.DefaultServeMux, database)
	dataapi.RegisterDiskScan(http.DefaultServeMux, collector.DiskScanFile)

	// Handle Graceful Shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		if localOnly {
			log.Printf("Starting Zenith Server on %s (local requests only)...", server.Addr)
		} else {
			log.Printf("Starting Zenith Server on %s (WARNING: reachable from the network, no authentication)...", server.Addr)
		}
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server failed: %v", err)
		}
	}()

	<-sigChan
	log.Println("Shutting down Zenith Server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP server shutdown error: %v", err)
	}

	log.Println("Zenith Server stopped.")
}

// extractPort parses a URL (e.g., http://localhost:8428) and returns the port as an int.
// If parsing fails, it returns the provided default.
func extractPort(urlStr string, defaultPort int) int {
	parts := strings.Split(urlStr, ":")
	if len(parts) >= 3 {
		// e.g., ["http", "//localhost", "8428"]
		portStr := strings.Trim(parts[len(parts)-1], "/")
		port, err := strconv.Atoi(portStr)
		if err == nil {
			return port
		}
	}
	return defaultPort
}

func startProcess(bin string, args ...string) *exec.Cmd {
	// Security fix for Windows: Go 1.19+ doesn't allow running executables
	// relative to current directory without an explicit path separator.
	if !filepath.IsAbs(bin) && !strings.Contains(bin, string(filepath.Separator)) {
		if _, err := os.Stat(bin); err == nil {
			bin = "." + string(filepath.Separator) + bin
		}
	}

	cmd := exec.Command(bin, args...)
	// Set stdout/stderr to files or just discard if they are too chatty
	// For debugging, we can redirect to files
	logFile, err := os.OpenFile(fmt.Sprintf("%s.log", strings.TrimSuffix(filepath.Base(bin), filepath.Ext(bin))), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0666)
	if err == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}

	log.Printf("Starting %s...", bin)
	if err := cmd.Start(); err != nil {
		log.Fatalf("Failed to start %s: %v", bin, err)
	}
	return cmd
}

func stopProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		log.Printf("Stopping process %d...", cmd.Process.Pid)

		// Windows doesn't support SIGTERM for child processes in the same way.
		// We'll try to be gentle but fall back to Kill quickly on Windows.
		if runtime.GOOS == "windows" {
			cmd.Process.Kill()
		} else {
			cmd.Process.Signal(syscall.SIGTERM)
		}

		// Wait for it to exit
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()

		select {
		case <-done:
			log.Println("Process exited.")
		case <-time.After(3 * time.Second):
			log.Println("Process timed out, killing...")
			cmd.Process.Kill()
		}
	}
}

func startScheduler(database *db.VictoriaDB, intervalStr string) {
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		log.Printf("Invalid interval format '%s', defaulting to 5m: %v", intervalStr, err)
		interval = 5 * time.Minute
	}

	// One ticker for everything, SRUM included. SRUM reads SRUDB.dat
	// incrementally (zenith_srum_state.json) and skips the copy when the file
	// hasn't changed, so running it every interval picks up a flush within one
	// interval instead of up to an hour later.
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Println("Running initial collection...")
	runCollection(database, intervalStr)
	go runSRUMCollection(database)

	for range ticker.C {
		log.Println("Running scheduled collection...")
		runCollection(database, intervalStr)
		go runSRUMCollection(database)
	}
}

// startDiskScanner runs the folder size scan now and then every interval.
// Scans walk the whole home folder, so they run on their own goroutine and
// far less often than regular collection.
func startDiskScanner(database *db.VictoriaDB, intervalStr string, opts collector.ScanOptions) {
	if strings.EqualFold(intervalStr, "off") || intervalStr == "0" || intervalStr == "" {
		log.Println("Folder size scan disabled")
		return
	}
	interval, err := time.ParseDuration(intervalStr)
	if err != nil || interval < time.Minute {
		log.Printf("Invalid disk_scan_interval %q, defaulting to 6h", intervalStr)
		interval = 6 * time.Hour
	}
	for {
		log.Println("Running folder size scan...")
		r, err := collector.CollectFolderScan(database, opts, collector.DiskScanFile)
		if err != nil {
			log.Printf("Error storing folder scan: %v", err)
		}
		for _, root := range r.Roots {
			log.Printf("Folder scan of %s: %.1f GB in %d files, %d unreadable folders (%.0fs)",
				root.Path, float64(root.Bytes)/1e9, root.Files, root.Errors, r.DurationSeconds)
		}
		time.Sleep(interval)
	}
}

func runCollection(database *db.VictoriaDB, duration string) {
	if err := collector.CollectLogs(database, duration); err != nil {
		log.Printf("Error collecting logs: %v", err)
	}
	if err := collector.CollectMetrics(database); err != nil {
		log.Printf("Error collecting metrics: %v", err)
	}
	if err := collector.CollectProcessMetrics(database); err != nil {
		log.Printf("Error collecting process metrics: %v", err)
	}
	log.Println("Finished collection.")
}

// srumRunning keeps SRUM runs from overlapping: a VSS copy and parse can
// take longer than a short collect_interval.
var srumRunning atomic.Bool

func runSRUMCollection(database *db.VictoriaDB) {
	if !srumRunning.CompareAndSwap(false, true) {
		log.Println("SRUM collection still running, skipping this interval")
		return
	}
	defer srumRunning.Store(false)
	if err := collector.ProbeSrumRegistry(); err != nil {
		log.Printf("Error probing SRUM registry: %v", err)
	}
	if err := collector.CollectSrumHistoricalMetrics(database); err != nil {
		log.Printf("Error collecting SRUM historical metrics: %v", err)
	}
}

func handleQuery(w http.ResponseWriter, r *http.Request, database *db.VictoriaDB, client llm.Provider, rlDB *rl.DB) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	log.Printf("Analyzing query: %s", req.Query)

	var sqlQuery string
	var results string
	var err error

	// Retry loop for SQL generation and execution (up to 3 attempts)
	maxRetries := 3
	for attempt := 1; attempt <= maxRetries; attempt++ {
		sqlQuery, err = client.GenerateSQL(req.Query)
		if err != nil {
			log.Printf("Attempt %d: Failed to generate MetricsQL: %v", attempt, err)
			if attempt == maxRetries {
				id, _ := rlDB.LogExperience("query", req.Query, "", fmt.Sprintf("Failed to generate SQL: %v", err))
				respondError(w, fmt.Sprintf("Failed to generate MetricsQL after %d attempts: %v", maxRetries, err), id)
				return
			}
			continue
		}

		log.Printf("Attempt %d: Executing Query: %s", attempt, sqlQuery)

		if strings.HasPrefix(strings.ToUpper(sqlQuery), "LOG:") {
			query := strings.TrimSpace(sqlQuery[4:])
			results, err = database.QueryLogs(query)
		} else {
			// Default to Metrics or explicit METRIC: prefix
			// If stripping METRIC: returned the same string, it might not have had the prefix or was already cleaned.
			// However, since GenerateSQL is supposed to return the prefix, we should be careful.
			// Let's use a more robust trim.
			actualQuery := sqlQuery
			if strings.HasPrefix(strings.ToUpper(actualQuery), "METRIC:") {
				actualQuery = strings.TrimSpace(actualQuery[7:])
			}
			results, err = database.QueryMetrics(actualQuery)
		}

		if err != nil {
			log.Printf("Attempt %d: Query Execution Error: %v", attempt, err)

			// Autonomous Self-Correction Logging: Log the failed query
			rlDB.LogExperience("query", req.Query, sqlQuery, fmt.Sprintf("Execution Error: %v", err))

			if attempt == maxRetries {
				id, _ := rlDB.LogExperience("query", req.Query, sqlQuery, fmt.Sprintf("Final Execution Error: %v", err))
				respondError(w, fmt.Sprintf("Failed to execute query after %d attempts: %v", maxRetries, err), id)
				return
			}
			continue
		}
		log.Printf("Attempt %d: Query Executed successfully.", attempt)
		// Success!
		break
	}

	// Handle empty results before calling ExplainResults
	results = strings.TrimSpace(results)
	if results == "" || results == "[]" || results == "{}" || strings.HasPrefix(results, "error") {
		results = "NO_DATA_FOUND"
	}

	explanation, err := client.ExplainResults(req.Query, sqlQuery, results)
	if err != nil {
		id, _ := rlDB.LogExperience("query", req.Query, sqlQuery, fmt.Sprintf("Failed to explain results: %v", err))
		respondError(w, fmt.Sprintf("Failed to explain results: %v", err), id)
		return
	}

	// Log successful experience
	id, _ := rlDB.LogExperience("query", req.Query, sqlQuery, "Success")
	log.Println("Query analysis finished.")
	respondJSON(w, QueryResponse{InteractionID: id, Answer: explanation})
}

// requireLLM reports whether an LLM provider is configured. If not, it
// writes a 503 explaining how to enable one and returns false.
func requireLLM(w http.ResponseWriter, client llm.Provider) bool {
	if client != nil {
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	json.NewEncoder(w).Encode(QueryResponse{Error: "no LLM provider is configured (llm_provider is \"none\"); set llm_provider to gemini, claude, ollama or llamacpp to use /query and /recommend, or use the /data API"})
	return false
}

func respondJSON(w http.ResponseWriter, resp interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
	log.Println("Response sent to client.")
}

func respondError(w http.ResponseWriter, msg string, id int64) {
	log.Println("Error:", msg)
	respondJSON(w, QueryResponse{InteractionID: id, Error: msg})
}

func handleRecommend(w http.ResponseWriter, r *http.Request, database *db.VictoriaDB, client llm.Provider, rlDB *rl.DB) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	log.Println("Generating recommendations...")

	var systemDataBuilder strings.Builder

	// CPU
	cpuRes, err := database.QueryMetrics("avg(cpu_usage_pct)")
	if err == nil {
		systemDataBuilder.WriteString(fmt.Sprintf("Global Avg CPU: %s\n", cpuRes))
	}

	// Memory
	memRes, err := database.QueryMetrics("avg(memory_used_mb)")
	if err == nil {
		systemDataBuilder.WriteString(fmt.Sprintf("Global Avg Memory Used (MB): %s\n", memRes))
	}

	// Top Processes by CPU
	topCPU, err := database.QueryMetrics("topk(5, process_cpu_pct)")
	if err == nil {
		systemDataBuilder.WriteString(fmt.Sprintf("Top 5 Processes by CPU:\n%s\n", topCPU))
	}

	// Top Processes by Memory
	topMem, err := database.QueryMetrics("topk(5, process_memory_mb)")
	if err == nil {
		systemDataBuilder.WriteString(fmt.Sprintf("Top 5 Processes by Memory:\n%s\n", topMem))
	}

	// Recent Error Logs
	errLogs, err := database.QueryLogs(`* | filter _msg:i(error) OR messageType:i(error) OR messageType:i(fault) | limit 10`)
	if err == nil {
		systemDataBuilder.WriteString(fmt.Sprintf("Recent Error Logs:\n%s\n", errLogs))
	}

	systemData := systemDataBuilder.String()
	log.Printf("System Data for Recommendations:\n%s", systemData)

	recommendations, err := client.GenerateRecommendations(systemData)
	if err != nil {
		id, _ := rlDB.LogExperience("recommend", "Generate system recommendations", "", fmt.Sprintf("Failed to generate recommendations: %v", err))
		respondError(w, fmt.Sprintf("Failed to generate recommendations: %v", err), id)
		return
	}

	id, _ := rlDB.LogExperience("recommend", "Generate system recommendations", "", "Success")
	log.Println("Recommendations generated successfully.")
	respondJSON(w, QueryResponse{InteractionID: id, Answer: recommendations})
}

// handleHealth is a cheap liveness check (no LLM or database calls), used by
// clients such as the Claude Code skill to confirm the server is running.
func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"status": "ok"}`))
}

// FeedbackRequest defines the payload for submitting RL feedback.
type FeedbackRequest struct {
	InteractionID int64 `json:"interaction_id"`
	Feedback      int   `json:"feedback"` // 1 = good, -1 = bad
}

func handleFeedback(w http.ResponseWriter, r *http.Request, rlDB *rl.DB) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req FeedbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if err := rlDB.UpdateFeedback(req.InteractionID, req.Feedback); err != nil {
		http.Error(w, fmt.Sprintf("Failed to update feedback: %v", err), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status": "ok"}`))
}
