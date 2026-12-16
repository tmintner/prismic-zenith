package ollama

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"stethos/pkg/llm"
	"time"
)

type Client struct {
	BaseURL string
	Model   string
	Client  *http.Client
}

type GenerateRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type GenerateResponse struct {
	Response string `json:"response"`
	Done     bool   `json:"done"`
	Error    string `json:"error,omitempty"`
}

func NewClient(baseURL, model string) *Client {
	if model == "" {
		model = "qwen2.5-coder:7b" // Default model
	}

	return &Client{
		BaseURL: baseURL,
		Model:   model,
		Client:  &http.Client{Timeout: 300 * time.Second},
	}
}

func (c *Client) generate(prompt string) (string, error) {
	reqBody := GenerateRequest{
		Model:  c.Model,
		Prompt: prompt,
		Stream: false,
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	resp, err := c.Client.Post(c.BaseURL+"/api/generate", "application/json", bytes.NewBuffer(data))
	if err != nil {
		return "", fmt.Errorf("failed to connect to Ollama: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ollama API error: %s", string(body))
	}

	var genResp GenerateResponse
	if err := json.NewDecoder(resp.Body).Decode(&genResp); err != nil {
		return "", err
	}

	if genResp.Error != "" {
		return "", fmt.Errorf("ollama error: %s", genResp.Error)
	}

	return genResp.Response, nil
}

func (c *Client) GenerateSQL(userQuery string) (string, error) {
	resp, err := c.generate(llm.SystemPrompt + "\n\n" + llm.QueryPrompt(userQuery))
	if err != nil {
		return "", err
	}

	return llm.CleanQuery(resp), nil
}

func (c *Client) ExplainResults(userQuery, sql, results string) (string, error) {
	prompt := fmt.Sprintf("System: You are Stethos, an AI expert in system performance. "+
		"Analyze the results below to answer the user's question. "+
		"Rules:\n"+
		"1. If the results are 'NO_DATA_FOUND' or empty, say 'No data found for this query'.\n"+
		"2. If results contain metrics with value 0, explain that those apps/processes showed no activity for that metric - do NOT say 'no data found'.\n"+
		"3. Do NOT invent names, PIDs, or values.\n"+
		"4. Do NOT use placeholders like 'Application X'.\n"+
		"5. Be extremely concise. If all values are 0, say so clearly.\n\n"+
		"User Query: %s\n"+
		"Request Executed: %s\n"+
		"Database Results: %s\n\n"+
		"Analysis:", userQuery, sql, results)

	return c.generate(prompt)
}

func (c *Client) GenerateRecommendations(systemData string) (string, error) {
	prompt := fmt.Sprintf("System: You are Stethos, an AI expert in system performance. "+
		"Based on the following recent system data, provide 3-5 concrete recommendations for performance improvement. "+
		"Be extremely concise, focus on actionable advice, and avoid conversational filler.\n\n"+
		"System Data:\n%s\n\nRecommendations:", systemData)

	return c.generate(prompt)
}
