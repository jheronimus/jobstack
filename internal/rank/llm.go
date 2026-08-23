package rank

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/db"
)

// CallRankLLMWithFailover calls OpenAI-compatible /chat/completions trying providers in priority order.
func CallRankLLMWithFailover(ctx context.Context, providers []db.Provider, systemPrompt, userPrompt string) (*EvaluationResponse, error) {
	if len(providers) == 0 {
		return nil, fmt.Errorf("no active AI providers configured")
	}

	httpClient := &http.Client{
		Timeout: 120 * time.Second,
	}

	var lastErr error

	for _, p := range providers {
		slog.Info("calling LLM classification provider", "name", p.Name, "model", p.Model, "priority", p.Priority)

		endpoint := strings.TrimRight(p.Endpoint, "/")
		if !strings.HasSuffix(endpoint, "/chat/completions") {
			endpoint += "/chat/completions"
		}

		payload := map[string]any{
			"model": p.Model,
			"messages": []map[string]string{
				{"role": "system", "content": systemPrompt},
				{"role": "user", "content": userPrompt},
			},
			"temperature": 0.1,
			"response_format": map[string]string{
				"type": "json_object",
			},
		}

		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal payload: %w", err)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			lastErr = err
			continue
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("HTTP-Referer", "https://jobstack.local")
		req.Header.Set("X-Title", "Jobstack")
		if p.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			slog.Warn("classification provider request failed", "name", p.Name, "error", err)
			lastErr = err
			continue
		}

		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if readErr != nil {
			slog.Warn("classification provider read response failed", "name", p.Name, "error", readErr)
			lastErr = readErr
			continue
		}

		if resp.StatusCode != http.StatusOK {
			slog.Warn("classification provider returned non-200 status", "name", p.Name, "status", resp.StatusCode, "body", string(respBody))
			lastErr = fmt.Errorf("provider %s HTTP %d: %s", p.Name, resp.StatusCode, string(respBody))
			continue
		}

		var chatResp struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}

		if err := json.Unmarshal(respBody, &chatResp); err != nil || len(chatResp.Choices) == 0 {
			slog.Warn("classification provider response unmarshal failed", "name", p.Name, "error", err)
			lastErr = fmt.Errorf("unmarshal chat response: %w", err)
			continue
		}

		content := strings.TrimSpace(chatResp.Choices[0].Message.Content)
		if strings.HasPrefix(content, "```json") {
			content = strings.TrimPrefix(content, "```json")
			content = strings.TrimSuffix(content, "```")
			content = strings.TrimSpace(content)
		} else if strings.HasPrefix(content, "```") {
			content = strings.TrimPrefix(content, "```")
			content = strings.TrimSuffix(content, "```")
			content = strings.TrimSpace(content)
		}

		var evalResult EvaluationResponse
		if err := json.Unmarshal([]byte(content), &evalResult); err != nil {
			slog.Warn("failed to parse JSON evaluations from LLM content", "name", p.Name, "content", content, "error", err)
			lastErr = fmt.Errorf("parse evaluations JSON: %w", err)
			continue
		}


		slog.Info("LLM classification succeeded", "provider", p.Name, "evaluations_returned", len(evalResult.AllItems()))
		return &evalResult, nil
	}

	return nil, fmt.Errorf("all classification AI providers failed, last error: %w", lastErr)
}
