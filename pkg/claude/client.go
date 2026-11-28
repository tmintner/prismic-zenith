// Package claude implements llm.Provider using Anthropic's Claude models
// (Claude Sonnet by default) through the official Anthropic Go SDK.
package claude

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// DefaultModel is the Claude model used when none is configured.
const DefaultModel = "claude-sonnet-5-5"

const systemPrompt = "You are Zenith, an AI agent focused on system analysis and performance. " +
	"You have access to two databases:\n" +
	"1. VictoriaMetrics (Metrics): numerical data over time (CPU, RAM, Disk I/O, Network), queried with MetricsQL (PromQL-compatible).\n" +
	"2. VictoriaLogs (Logs): event logs (Windows Event Log, macOS unified log), queried with LogsQL (`field:value` or `field:\"value\"`).\n" +
	"All time filtering is handled by the server. Be extremely concise, focus on the data, and avoid conversational filler."

// Config holds the settings for the Claude provider.
type Config struct {
	// APIKey is the Anthropic API key. If empty, the SDK falls back to its
	// standard credential lookup (ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, ...).
	APIKey string
	// BaseURL optionally overrides the API endpoint (e.g. an internal gateway).
	BaseURL string
	// Model is the Claude model ID. Defaults to DefaultModel.
	Model string
	// RefusalFallback enables server-side refusal fallbacks (beta). Disable it
	// if the configured endpoint does not support beta features.
	RefusalFallback bool
	// Timeout bounds a single request. Defaults to 2 minutes.
	Timeout time.Duration
}

// Client implements llm.Provider for Claude.
type Client struct {
	ctx             context.Context
	client          anthropic.Client
	model           string
	refusalFallback bool
}

// NewClient creates a Claude provider.
func NewClient(ctx context.Context, cfg Config) *Client {
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 2 * time.Minute
	}

	opts := []option.RequestOption{option.WithRequestTimeout(cfg.Timeout)}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}

	return &Client{
		ctx:             ctx,
		client:          anthropic.NewClient(opts...),
		model:           cfg.Model,
		refusalFallback: cfg.RefusalFallback,
	}
}

// Model returns the configured model ID.
func (c *Client) Model() string { return c.model }

func (c *Client) generate(prompt string, effort anthropic.BetaOutputConfigEffort, maxTokens int64) (string, error) {
	params := anthropic.BetaMessageNewParams{
		Model:        c.model,
		MaxTokens:    maxTokens,
		System:       []anthropic.BetaTextBlockParam{{Text: systemPrompt}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: effort},
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(prompt)),
		},
	}
	if c.refusalFallback {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	resp, err := c.client.Beta.Messages.New(c.ctx, params)
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			return "", fmt.Errorf("claude API error (status %d): %w", apiErr.StatusCode, err)
		}
		return "", fmt.Errorf("failed to reach Claude API: %w", err)
	}

	if resp.StopReason == anthropic.BetaStopReasonRefusal {
		return "", fmt.Errorf("claude declined the request (category: %s)", resp.StopDetails.Category)
	}

	var sb strings.Builder
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			sb.WriteString(text.Text)
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", fmt.Errorf("empty response from Claude (stop reason: %s)", resp.StopReason)
	}
	return out, nil
}

func (c *Client) GenerateSQL(userQuery string) (string, error) {
	prompt := fmt.Sprintf("Based on the following user query, provide ONLY ONE database query prefixed with 'METRIC:' or 'LOG:'. "+
		"Do NOT include explanation or markdown.\n\n"+
		"Metrics (VictoriaMetrics - MetricsQL):\n"+
		"- System-wide (NO label filter needed): cpu_usage_pct, memory_used_mb\n"+
		"- Per-process (use label `process_name`): process_cpu_pct, process_memory_mb\n"+
		"- SRUM app history (labels `app_name`, `user_name`; ALWAYS filter `source=\"srum\"`): srum_app_cycle_time_total, srum_app_foreground_cycle_time_total, srum_app_background_cycle_time_total, srum_app_bytes_read_total, srum_app_bytes_written_total. Each sample is the usage during ONE period of about an hour, stored at its real time: use `sum_over_time(m{source=\"srum\"}[30d])` for totals and `last_over_time(m{source=\"srum\"}[3h])` for the latest period.\n"+
		"- Live process uptime (label `app_name`): srum_app_duration_ms\n"+
		"- SRUM network (NO label needed): srum_network_bytes_sent_total, srum_network_bytes_received_total\n\n"+
		"Logs (VictoriaLogs - LogsQL):\n"+
		"- Fields: processName, subsystem, category, messageType, _msg (the message text)\n"+
		"- Syntax: `field:value` or `field:\"exact string\"`\n\n"+
		"Rules:\n"+
		"1. Return ONLY ONE line. Do NOT truncate metric names.\n"+
		"2. NEVER add a label filter unless the user asks about a specific app or process (except the required `source=\"srum\"` filter on SRUM app metrics).\n"+
		"3. NEVER use placeholder label values like 'your_process_name'. Omit the label entirely.\n"+
		"4. NEVER combine metrics and logs in the same query. Choose ONE.\n"+
		"5. SRUM data is exclusively METRICS, never LOGS.\n"+
		"6. NEVER compare metrics to strings. To check for existence, use `metric_name > 0`.\n"+
		"7. MetricsQL regex uses `=~`, e.g., `process_cpu_pct{process_name=~\"(?i)ollama\"}`.\n"+
		"8. MetricsQL uses lowercase logical operators: `and`, `or`, `unless`.\n"+
		"9. MetricsQL NEVER uses SQL syntax like `ORDER BY` or `LIMIT`. To rank results, use `topk(n, metric)`.\n"+
		"10. LogsQL uses `:` for equality (NEVER `=` or `==`).\n"+
		"11. LogsQL NEVER uses comparison operators like `>`, `<`, `>=`, `<=`. Use `:` for all filters.\n"+
		"12. LogsQL NEVER uses time-related keywords in the query string (e.g., `timestamp`, `@timestamp`, `now`, `24h`, `1d`).\n"+
		"13. NEVER use square brackets `[]` for filters or grouping in LogsQL.\n"+
		"14. For arithmetic, do NOT repeat the prefix.\n\n"+
		"Example 'System performance': `METRIC:avg(cpu_usage_pct)`\n"+
		"Example 'Memory': `METRIC:avg(memory_used_mb)`\n"+
		"Example 'Process CPU': `METRIC:topk(5, process_cpu_pct)`\n"+
		"Example 'Any SRUM data': `METRIC:count(last_over_time(srum_app_bytes_read_total{source=\"srum\"}[30d]))`\n"+
		"Example 'Most disk IO apps': `METRIC:topk(10, sum by (app_name) (sum_over_time(srum_app_bytes_written_total{source=\"srum\"}[30d])))`\n"+
		"Example 'Most CPU apps (SRUM)': `METRIC:topk(10, sum by (app_name) (sum_over_time(srum_app_cycle_time_total{source=\"srum\"}[30d])))`\n"+
		"Example LogsQL: `LOG:_msg:\"error\" AND processName:\"wifid\"`\n\n"+
		"Query: %s", userQuery)

	resp, err := c.generate(prompt, anthropic.BetaOutputConfigEffortLow, 4096)
	if err != nil {
		return "", err
	}
	return cleanSQL(resp), nil
}

func (c *Client) ExplainResults(userQuery, sql, results string) (string, error) {
	prompt := fmt.Sprintf("Analyze the database results below to answer the user's question.\n\n"+
		"Rules:\n"+
		"1. If the results are 'NO_DATA_FOUND' or empty, say 'No data found for this query'.\n"+
		"2. If results contain metrics with value 0, explain that those apps/processes showed no activity for that metric - do NOT say 'no data found'.\n"+
		"3. Do NOT invent application names, process IDs, or numerical values.\n"+
		"4. Do NOT use placeholder names like 'Application X' or 'Process 123'.\n"+
		"5. Be extremely concise. If all values are 0, say so clearly.\n\n"+
		"User Query: %s\n"+
		"Query Executed: %s\n"+
		"Database Results: %s", userQuery, sql, results)

	return c.generate(prompt, anthropic.BetaOutputConfigEffortLow, 8192)
}

func (c *Client) GenerateRecommendations(systemData string) (string, error) {
	prompt := fmt.Sprintf("Based on the following recent system data, provide 3-5 concrete recommendations for performance improvement. "+
		"Be extremely concise, focus on actionable advice, and avoid conversational filler.\n\n"+
		"System Data:\n%s", systemData)

	return c.generate(prompt, anthropic.BetaOutputConfigEffortMedium, 16000)
}

// cleanSQL extracts a single METRIC:/LOG: query line from the model output.
func cleanSQL(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```sql")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.Trim(strings.TrimSpace(s), "`")

	var selected string
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		trimmed := strings.Trim(strings.TrimSpace(line), "`")
		upper := strings.ToUpper(trimmed)
		if strings.HasPrefix(upper, "METRIC:") || strings.HasPrefix(upper, "LOG:") {
			selected = trimmed
			break
		}
	}
	if selected == "" {
		for _, line := range lines {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				selected = trimmed
				break
			}
		}
	}
	if selected == "" {
		return s
	}

	hasLog := strings.HasPrefix(strings.ToUpper(selected), "LOG:")

	res := strings.NewReplacer("METRIC:", "", "metric:", "", "Metric:", "").Replace(selected)
	res = strings.NewReplacer("LOG:", "", "log:", "", "Log:", "").Replace(res)
	res = strings.TrimSpace(res)

	if strings.HasPrefix(res, "[") && strings.HasSuffix(res, "]") {
		res = strings.TrimSpace(res[1 : len(res)-1])
	}

	if hasLog {
		timeFilters := []string{
			"AND TIMESTAMP", "AND @TIMESTAMP", "AND _TIME",
			"TIMESTAMP:", "@TIMESTAMP:", "_TIME:",
		}
		for _, tf := range timeFilters {
			if idx := strings.Index(strings.ToUpper(res), tf); idx != -1 {
				res = res[:idx]
				break
			}
		}
		if idx := strings.Index(res, " > "); idx != -1 {
			res = res[:idx]
		}
		return "LOG:" + strings.TrimSpace(res)
	}
	return "METRIC:" + strings.TrimSpace(res)
}
