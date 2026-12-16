// Package claude implements llm.Provider using Anthropic's Claude models
// (Claude Sonnet by default) through the official Anthropic Go SDK.
package claude

import (
	"context"
	"errors"
	"fmt"
	"stethos/pkg/llm"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// DefaultModel is the Claude model used when none is configured.
const DefaultModel = "claude-sonnet-5-5"

const systemPrompt = "You are Stethos, an AI agent focused on system analysis and performance. Be extremely concise, focus on the data, and avoid conversational filler."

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
	resp, err := c.generate(llm.QueryPrompt(userQuery), anthropic.BetaOutputConfigEffortLow, 4096)
	if err != nil {
		return "", err
	}
	return llm.CleanQuery(resp), nil
}

func (c *Client) ExplainResults(userQuery, sql, results string) (string, error) {
	prompt := fmt.Sprintf("Analyze the results below to answer the user's question.\n\n"+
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
