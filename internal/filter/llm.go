package filter

import (
	"context"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

// LLMItem represents a single normalized job item returned by the LLM.
type LLMItem struct {
	SourceFingerprint string `json:"source_fingerprint"`
	Title             string `json:"title"`
	Company           string `json:"company"`
	Employer          string `json:"employer"`
	Responsibilities  string `json:"responsibilities"`
	URL               string `json:"url"`
	Location          string `json:"location"`
	WorkMode          string `json:"work_mode"`
	Salary            struct {
		FromAmount int    `json:"from_amount"`
		ToAmount   int    `json:"to_amount"`
		Currency   string `json:"currency"`
	} `json:"salary"`
}

// LLMResponse is the top-level structured envelope returned by the normalization prompt.
type LLMResponse struct {
	Items []LLMItem `json:"items"`
}

// CallLLMWithFailover runs the normalization prompt against configured
// providers (with failover) and returns the structured LLM response.
func CallLLMWithFailover(ctx context.Context, providers []db.Provider, systemPrompt, userPrompt string) (*LLMResponse, error) {
	var result LLMResponse
	if err := llm.CallJSON(ctx, providers, systemPrompt, userPrompt, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
