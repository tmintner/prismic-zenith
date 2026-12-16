package gemini

import (
	"context"
	"fmt"
	"stethos/pkg/llm"

	"github.com/google/generative-ai-go/genai"
	"google.golang.org/api/option"
)

type Client struct {
	Ctx    context.Context
	Model  *genai.GenerativeModel
	Client *genai.Client
}

func NewClient(ctx context.Context, apiKey string) (*Client, error) {
	client, err := genai.NewClient(ctx, option.WithAPIKey(apiKey))
	if err != nil {
		return nil, err
	}

	model := client.GenerativeModel("gemini-3-flash-preview")

	// System instruction to act as a system analyst
	model.SystemInstruction = &genai.Content{
		Parts: []genai.Part{
			genai.Text(llm.SystemPrompt),
		},
	}

	return &Client{
		Ctx:    ctx,
		Model:  model,
		Client: client,
	}, nil
}

func (c *Client) GenerateSQL(userQuery string) (string, error) {
	resp, err := c.Model.GenerateContent(c.Ctx, genai.Text(llm.QueryPrompt(userQuery)))
	if err != nil {
		return "", err
	}

	if len(resp.Candidates) == 0 {
		return "", fmt.Errorf("no response from Gemini")
	}

	out := ""
	for _, part := range resp.Candidates[0].Content.Parts {
		if text, ok := part.(genai.Text); ok {
			out += string(text)
		}
	}

	return llm.CleanQuery(out), nil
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
		"Request Executed: %s\n"+
		"Database Results: %s\n\n"+
		"Explanation:", userQuery, sql, results)

	resp, err := c.Model.GenerateContent(c.Ctx, genai.Text(prompt))
	if err != nil {
		return "", err
	}

	explanation := ""
	for _, part := range resp.Candidates[0].Content.Parts {
		if text, ok := part.(genai.Text); ok {
			explanation += string(text)
		}
	}

	return explanation, nil
}

func (c *Client) GenerateRecommendations(systemData string) (string, error) {
	prompt := fmt.Sprintf("You are Stethos, an AI expert in system performance.\n"+
		"Based on the following recent system data, provide 3-5 concrete recommendations for performance improvement.\n"+
		"Be extremely concise, focus on actionable advice, and avoid conversational filler.\n\n"+
		"System Data:\n%s\n\nRecommendations:", systemData)

	resp, err := c.Model.GenerateContent(c.Ctx, genai.Text(prompt))
	if err != nil {
		return "", err
	}

	if len(resp.Candidates) == 0 {
		return "", fmt.Errorf("no response from Gemini")
	}

	recommendations := ""
	for _, part := range resp.Candidates[0].Content.Parts {
		if text, ok := part.(genai.Text); ok {
			recommendations += string(text)
		}
	}

	return recommendations, nil
}
