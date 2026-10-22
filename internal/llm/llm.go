package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/db"
)

var (
	defaultHTTPClient  = &http.Client{Timeout: 300 * time.Second}
	decisionHTTPClient = &http.Client{Timeout: 30 * time.Second}
	healthHTTPClient   = &http.Client{Timeout: 5 * time.Second}
)

// RequestType denotes the inference execution mode.
type RequestType string

const (
	TypeDecision RequestType = "decision"
	TypeJSON     RequestType = "json"
	TypeText     RequestType = "text"
)

// Request contains prompt payloads and schema constraints for LLM inference.
type Request struct {
	Type             RequestType
	Prompt           string
	System           string
	JSONSchema       string
	Temperature      float64
	FrequencyPenalty *float64
	PresencePenalty  *float64
	RepeatPenalty    *float64
}

// Response contains structured or text output from the LLM.
type Response struct {
	Text        string
	Probability float64
	Raw         any
}

// Config holds connection parameters for the local LLM server.
type Config struct {
	Endpoint     string
	System1Model string
	System2Model string
}

// HealthStatus reports the reachability and readiness of the LLM server.
type HealthStatus struct {
	IsConfigured bool
	IsHealthy    bool
	Message      string
	Endpoint     string
}

// GetConfig retrieves endpoint and model settings from the database store.
func GetConfig(ctx context.Context, st *db.Store) Config {
	ep, _ := st.GetSetting(ctx, "endpoint")
	if strings.TrimSpace(ep) == "" {
		ep, _ = st.GetSetting(ctx, "llmd_endpoint")
	}
	if strings.TrimSpace(ep) == "" {
		ep = "http://127.0.0.1:8080"
	}

	s1, _ := st.GetSetting(ctx, "system1_model")
	if strings.TrimSpace(s1) == "" {
		s1 = "laya"
	}

	s2, _ := st.GetSetting(ctx, "system2_model")
	if strings.TrimSpace(s2) == "" {
		s2 = "qwen"
	}

	return Config{
		Endpoint:     strings.TrimRight(strings.TrimSpace(ep), "/"),
		System1Model: strings.TrimSpace(s1),
		System2Model: strings.TrimSpace(s2),
	}
}

// CheckHealth verifies server reachability and model availability.
func CheckHealth(ctx context.Context, endpoint string, models ...string) HealthStatus {
	if endpoint == "" {
		endpoint = "http://127.0.0.1:8080"
	}
	endpoint = strings.TrimRight(endpoint, "/")

	// 1. Try querying models list
	modelsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/models", nil)
	if err == nil {
		if resp, err := healthHTTPClient.Do(modelsReq); err == nil {
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode == http.StatusOK {
				var data struct {
					Data []struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&data); err == nil && len(data.Data) > 0 {
					return HealthStatus{
						IsConfigured: true,
						IsHealthy:    true,
						Message:      fmt.Sprintf("LLM Router активен (%d моделей доступно)", len(data.Data)),
						Endpoint:     endpoint,
					}
				}
				return HealthStatus{
					IsConfigured: true,
					IsHealthy:    true,
					Message:      "LLM Router активен",
					Endpoint:     endpoint,
				}
			}
		}
	}

	// 2. Fallback to /health
	healthReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка создания запроса: %v", err),
			Endpoint:     endpoint,
		}
	}

	resp, err := healthHTTPClient.Do(healthReq)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Сервер LLM недоступен (%s)", endpoint),
			Endpoint:     endpoint,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Сервер вернул HTTP %d", resp.StatusCode),
			Endpoint:     endpoint,
		}
	}

	return HealthStatus{
		IsConfigured: true,
		IsHealthy:    true,
		Message:      "Сервер LLM активен",
		Endpoint:     endpoint,
	}
}

// Prompt executes an LLM request by reading configuration from the database store.
func Prompt(ctx context.Context, st *db.Store, req Request) (*Response, error) {
	cfg := GetConfig(ctx, st)
	return PromptWithConfig(ctx, cfg, req)
}

// PromptWithConfig executes an LLM request against the specified configuration.
func PromptWithConfig(ctx context.Context, cfg Config, req Request) (*Response, error) {
	// Chunk / truncate large prompts to stay comfortably within context bounds
	if runes := []rune(req.Prompt); len(runes) > 3000 {
		req.Prompt = string(runes[:3000])
	}

	switch req.Type {
	case TypeDecision:
		return dispatchDecision(ctx, cfg, req)
	case TypeJSON, TypeText:
		return dispatchChatCompletion(ctx, cfg, req)
	default:
		return nil, fmt.Errorf("unsupported llm request type: %s", req.Type)
	}
}

func dispatchDecision(ctx context.Context, cfg Config, req Request) (*Response, error) {
	instructions := req.System
	if strings.TrimSpace(instructions) == "" {
		instructions = "Является ли этот текст вакансией о найме или работе?"
	}

	prompt := req.Prompt
	if runes := []rune(prompt); len(runes) > 800 {
		prompt = string(runes[:800])
	}

	payload := map[string]any{
		"model": cfg.System1Model,
		"state": prompt,
		"questions": map[string]any{
			"is_job": map[string]any{
				"type":         "noul",
				"instructions": instructions,
			},
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal systemone payload: %w", err)
	}

	for _, path := range []string{"/v1/systemone", "/decide"} {
		url := cfg.Endpoint + path
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
		if err != nil {
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := decisionHTTPClient.Do(httpReq)
		if err != nil {
			continue
		}

		if resp.StatusCode == http.StatusOK {
			var result struct {
				Answers map[string]struct {
					Type        string   `json:"type"`
					Probability float64  `json:"probability"`
					Confidence  float64  `json:"confidence"`
					Noul        *float64 `json:"noul"`
					Score       *float64 `json:"score"`
					Choice      any      `json:"choice"`
					Answer      any      `json:"answer"`
				} `json:"answers"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&result)
			_ = resp.Body.Close()
			if decodeErr == nil {
				if ans, ok := result.Answers["is_job"]; ok {
					prob := ans.Probability
					if ans.Noul != nil {
						prob = *ans.Noul
					} else if ans.Score != nil {
						prob = *ans.Score
					} else if prob == 0 && ans.Confidence > 0 {
						if b, ok := ans.Answer.(bool); ok && !b {
							prob = 1.0 - ans.Confidence
						} else {
							prob = ans.Confidence
						}
					}
					return &Response{
						Probability: prob,
						Raw:         result,
					}, nil
				}
			}
		} else {
			_ = resp.Body.Close()
		}
	}

	// Fallback to OpenAI chat completions if decision endpoints are not supported by server
	return fallbackDecisionChat(ctx, cfg, req, instructions)
}

func fallbackDecisionChat(ctx context.Context, cfg Config, req Request, instructions string) (*Response, error) {
	schema := `{"type":"object","properties":{"is_job":{"type":"boolean"}},"required":["is_job"]}`
	chatReq := Request{
		Type:        TypeJSON,
		System:      "Ты строгий классификатор. " + instructions + " Ответ строго в формате JSON: {\"is_job\": boolean}",
		Prompt:      req.Prompt,
		JSONSchema:  schema,
		Temperature: 0.1,
	}

	chatResp, err := dispatchChatCompletion(ctx, cfg, chatReq)
	if err != nil {
		return nil, fmt.Errorf("decision fallback chat completions: %w", err)
	}

	var parsed struct {
		IsJob bool `json:"is_job"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(chatResp.Text)), &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal decision fallback json: %w", err)
	}

	prob := 0.1
	if parsed.IsJob {
		prob = 0.95
	}
	return &Response{
		Text:        chatResp.Text,
		Probability: prob,
		Raw:         parsed,
	}, nil
}

func dispatchChatCompletion(ctx context.Context, cfg Config, req Request) (*Response, error) {
	temp := req.Temperature
	if temp <= 0 {
		temp = 0.1
	}

	var messages []map[string]string
	if strings.TrimSpace(req.System) != "" {
		messages = append(messages, map[string]string{
			"role":    "system",
			"content": req.System,
		})
	}
	messages = append(messages, map[string]string{
		"role":    "user",
		"content": req.Prompt,
	})

	freqPenalty := 0.3
	if req.FrequencyPenalty != nil {
		freqPenalty = *req.FrequencyPenalty
	}
	presPenalty := 0.3
	if req.PresencePenalty != nil {
		presPenalty = *req.PresencePenalty
	}
	repPenalty := 1.1
	if req.RepeatPenalty != nil {
		repPenalty = *req.RepeatPenalty
	}

	payload := map[string]any{
		"model":             cfg.System2Model,
		"messages":          messages,
		"temperature":       temp,
		"frequency_penalty": freqPenalty,
		"presence_penalty":  presPenalty,
		"repeat_penalty":    repPenalty,
	}

	// Enforce GBNF grammar via OpenAI structured outputs if JSON schema is requested
	if req.Type == TypeJSON && strings.TrimSpace(req.JSONSchema) != "" {
		var schemaMap any
		if err := json.Unmarshal([]byte(req.JSONSchema), &schemaMap); err == nil {
			payload["response_format"] = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "structured_output",
					"strict": true,
					"schema": schemaMap,
				},
			}
		} else {
			payload["response_format"] = map[string]string{"type": "json_object"}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completions payload: %w", err)
	}

	url := cfg.Endpoint + "/v1/chat/completions"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create chat completions request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := defaultHTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("dispatch chat completions: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("chat completions returned HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode chat completions response: %w", err)
	}

	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("chat completions returned 0 choices")
	}

	content := strings.TrimSpace(result.Choices[0].Message.Content)
	if content == "" {
		content = strings.TrimSpace(result.Choices[0].Message.ReasoningContent)
	}
	if req.Type == TypeJSON && strings.HasPrefix(content, "```") {
		content = strings.TrimPrefix(content, "```json")
		content = strings.TrimPrefix(content, "```")
		content = strings.TrimSuffix(content, "```")
		content = strings.TrimSpace(content)
	}

	return &Response{
		Text: content,
		Raw:  result,
	}, nil
}
