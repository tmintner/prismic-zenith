package llamacpp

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
	Client  *http.Client
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Messages []ChatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
}

type ChatResponse struct {
	Choices []struct {
		Message ChatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		Client:  &http.Client{Timeout: 300 * time.Second},
	}
}

func (c *Client) generate(prompt string, systemPrompt string) (string, error) {
	messages := []ChatMessage{}
	if systemPrompt != "" {
		messages = append(messages, ChatMessage{Role: "system", Content: systemPrompt})
	}
	messages = append(messages, ChatMessage{Role: "user", Content: prompt})

	reqBody := ChatRequest{
		Messages: messages,
		Stream:   false,
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	resp, err := c.Client.Post(c.BaseURL+"/v1/chat/completions", "application/json", bytes.NewBuffer(data))
	if err != nil {
		return "", fmt.Errorf("failed to connect to llama.cpp: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("llama.cpp API error: %s", string(body))
	}

	var chatResp ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", err
	}

	if chatResp.Error != nil && chatResp.Error.Message != "" {
		return "", fmt.Errorf("llama.cpp error: %s", chatResp.Error.Message)
	}

	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("no response choices returned")
	}

	return chatResp.Choices[0].Message.Content, nil
}

func (c *Client) GenerateSQL(userQuery string) (string, error) {
	resp, err := c.generate(llm.QueryPrompt(userQuery), llm.SystemPrompt)
	if err != nil {
		return "", err
	}

	return llm.CleanQuery(resp), nil
}

func (c *Client) ExplainResults(userQuery, sql, results string) (string, error) {
	systemPrompt := "You are Stethos, an AI expert in system performance. " +
		"Analyze the results below to answer the user's question. " +
		"Rules:\n" +
		"1. If the results are 'NO_DATA_FOUND' or empty, you MUST say 'No data found for this query'.\n" +
		"2. Do NOT invent names, PIDs, or values.\n" +
		"3. Do NOT use placeholders like 'Application X'.\n" +
		"4. Be extremely concise."

	prompt := fmt.Sprintf("User Query: %s\nRequest Executed: %s\nDatabase Results: %s\n\nAnalysis:", userQuery, sql, results)

	return c.generate(prompt, systemPrompt)
}

func (c *Client) GenerateRecommendations(systemData string) (string, error) {
	systemPrompt := "You are Stethos, an AI expert in system performance. " +
		"Based on the following recent system data, provide 3-5 concrete recommendations for performance improvement. " +
		"Be extremely concise, focus on actionable advice, and avoid conversational filler."

	prompt := fmt.Sprintf("System Data:\n%s\n\nRecommendations:", systemData)

	return c.generate(prompt, systemPrompt)
}
