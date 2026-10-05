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

// HealthStatus reports the reachability and model availability of an LLM provider.
type HealthStatus struct {
	IsConfigured    bool
	IsHealthy       bool
	Message         string
	AvailableModels []string
}

// CheckHealth verifies provider reachability, auth, and model existence via GET /models without consuming tokens.
func CheckHealth(ctx context.Context, p db.Provider) HealthStatus {
	if strings.TrimSpace(p.Endpoint) == "" || strings.TrimSpace(p.Model) == "" {
		return HealthStatus{
			IsConfigured: false,
			IsHealthy:    false,
			Message:      "Провайдер или модель не настроены",
		}
	}

	endpoint := strings.TrimRight(p.Endpoint, "/")
	endpoint = strings.TrimSuffix(endpoint, "/chat/completions")
	if !strings.HasSuffix(endpoint, "/models") {
		endpoint += "/models"
	}

	httpClient := &http.Client{
		Timeout: 5 * time.Second,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка создания запроса: %v", err),
		}
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("HTTP-Referer", "https://jobstack.local")
	req.Header.Set("X-Title", "Jobstack")
	req.Header.Set("x-opencode-session", "jobstack")
	req.Header.Set("User-Agent", "Jobstack/1.0")
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка подключения к провайдеру: %v", err),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка чтения ответа: %v", err),
		}
	}

	if resp.StatusCode != http.StatusOK {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Провайдер вернул HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes))),
		}
	}

	var modelsResp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}

	if err := json.Unmarshal(bodyBytes, &modelsResp); err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    true,
			Message:      "Эндпоинт доступен",
		}
	}

	var modelIDs []string
	for _, m := range modelsResp.Data {
		if m.ID != "" {
			modelIDs = append(modelIDs, m.ID)
		}
	}
	for _, m := range modelsResp.Models {
		if m.ID != "" {
			modelIDs = append(modelIDs, m.ID)
		}
	}

	if len(modelIDs) > 0 {
		modelFound := false
		for _, id := range modelIDs {
			if strings.EqualFold(id, p.Model) {
				modelFound = true
				break
			}
		}
		if !modelFound {
			return HealthStatus{
				IsConfigured:    true,
				IsHealthy:       false,
				Message:         fmt.Sprintf("Модель %q не найдена у провайдера", p.Model),
				AvailableModels: modelIDs,
			}
		}
	}

	return HealthStatus{
		IsConfigured:    true,
		IsHealthy:       true,
		Message:         fmt.Sprintf("Модель %q доступна", p.Model),
		AvailableModels: modelIDs,
	}
}

// CallJSON runs an OpenAI-compatible /chat/completions request, trying
// configured providers in priority order, and decodes the model's JSON
// content into v (a pointer to a struct). Code-fence wrappers (```json)
// are stripped before decoding.
func CallJSON(ctx context.Context, providers []db.Provider, systemPrompt, userPrompt string, v any) error {
	if len(providers) == 0 {
		return fmt.Errorf("no active AI providers configured")
	}

	httpClient := &http.Client{
		Timeout: 45 * time.Second,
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
		req.Header.Set("x-opencode-session", "jobstack")
		req.Header.Set("User-Agent", "Jobstack/1.0")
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
		if rest, ok := strings.CutPrefix(content, "```json"); ok {
			content = strings.TrimSuffix(rest, "```")
		} else if rest, ok := strings.CutPrefix(content, "```"); ok {
			content = strings.TrimSuffix(rest, "```")
		}
		content = strings.TrimSpace(content)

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
