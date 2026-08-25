package llm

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

// CallJSON runs an OpenAI-compatible /chat/completions request, trying
// configured providers in priority order, and decodes the model's JSON
// content into v (a pointer to a struct). Code-fence wrappers (```json)
// are stripped before decoding.
func CallJSON(ctx context.Context, providers []db.Provider, systemPrompt, userPrompt string, v any) error {
	if len(providers) == 0 {
		return fmt.Errorf("no active AI providers configured")
	}

	httpClient := &http.Client{
		Timeout: 120 * time.Second,
	}

	var lastErr error

	for _, p := range providers {
		slog.Info("calling LLM provider", "name", p.Name, "model", p.Model, "priority", p.Priority)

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
			return fmt.Errorf("marshal payload: %w", err)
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
			slog.Warn("provider request failed", "name", p.Name, "error", err)
			lastErr = err
			continue
		}

		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if readErr != nil {
			slog.Warn("provider read response failed", "name", p.Name, "error", readErr)
			lastErr = readErr
			continue
		}

		if resp.StatusCode != http.StatusOK {
			slog.Warn("provider returned non-200 status", "name", p.Name, "status", resp.StatusCode, "body", string(respBody))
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
			slog.Warn("provider response unmarshal failed", "name", p.Name, "error", err)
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

		if err := json.Unmarshal([]byte(content), v); err != nil {
			slog.Warn("failed to parse JSON from LLM content", "name", p.Name, "content", content, "error", err)
			lastErr = fmt.Errorf("parse JSON: %w", err)
			continue
		}

		slog.Info("LLM completion succeeded", "provider", p.Name)
		return nil
	}

	return fmt.Errorf("all AI providers failed, last error: %w", lastErr)
}
