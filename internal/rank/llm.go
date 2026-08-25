package rank

import (
	"context"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

// CallRankLLMWithFailover runs the classification prompt against configured
// providers (with failover) and returns the structured evaluation response.
func CallRankLLMWithFailover(ctx context.Context, providers []db.Provider, systemPrompt, userPrompt string) (*EvaluationResponse, error) {
	var result EvaluationResponse
	if err := llm.CallJSON(ctx, providers, systemPrompt, userPrompt, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
