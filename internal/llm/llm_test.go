package llm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

func TestCheckHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" || r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "laya"},
					{"id": "qwen"},
				},
			})
			return
		}
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	ctx := context.Background()

	// Healthy with models
	status := llm.CheckHealth(ctx, server.URL, "laya", "qwen")
	if !status.IsHealthy {
		t.Fatalf("expected healthy, got: %v", status)
	}

	// Down
	statusDown := llm.CheckHealth(ctx, "http://127.0.0.1:54321")
	if statusDown.IsHealthy {
		t.Fatal("expected unhealthy for non-existent server")
	}
}

func TestPrompt_DecisionSystemOne(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req["model"] != "laya" {
			t.Errorf("expected model 'laya', got %v", req["model"])
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "laya",
			"answers": map[string]any{
				"is_job": map[string]any{
					"type":        "noul",
					"probability": 0.85,
				},
			},
		})
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("db open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "endpoint", server.URL)
	_ = st.SetSetting(ctx, "system1_model", "laya")

	resp, err := llm.Prompt(ctx, st, llm.Request{
		Type:   llm.TypeDecision,
		Prompt: "Ищем Senior Product Manager в финтех проект",
		System: "Является ли этот текст вакансией о найме или работе?",
	})
	if err != nil {
		t.Fatalf("Prompt decision error: %v", err)
	}
	if resp.Probability != 0.85 {
		t.Fatalf("expected probability 0.85, got %f", resp.Probability)
	}
}

func TestPrompt_DecisionFallback(t *testing.T) {
	ctx := context.Background()
	// Server returns 404 on /v1/systemone, but implements /v1/chat/completions
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": `{"is_job": true}`,
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("db open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "endpoint", server.URL)

	resp, err := llm.Prompt(ctx, st, llm.Request{
		Type:   llm.TypeDecision,
		Prompt: "Ищем маркетолога",
	})
	if err != nil {
		t.Fatalf("Prompt fallback error: %v", err)
	}
	if resp.Probability < 0.70 {
		t.Fatalf("expected high probability from fallback true, got %f", resp.Probability)
	}
}

func TestPrompt_JSONChatCompletions(t *testing.T) {
	ctx := context.Background()
	var receivedPayload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&receivedPayload)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"title":"Product Manager","company":"TechCorp"}`,
					},
				},
			},
		})
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("db open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "endpoint", server.URL)
	_ = st.SetSetting(ctx, "system2_model", "qwen")

	schema := `{"type":"object","properties":{"title":{"type":"string"},"company":{"type":"string"}},"required":["title","company"]}`
	resp, err := llm.Prompt(ctx, st, llm.Request{
		Type:        llm.TypeJSON,
		System:      "Extract job info",
		Prompt:      "Job description here",
		JSONSchema:  schema,
		Temperature: 0.1,
	})
	if err != nil {
		t.Fatalf("Prompt JSON error: %v", err)
	}
	if !strings.Contains(resp.Text, "Product Manager") {
		t.Fatalf("unexpected response text: %s", resp.Text)
	}

	// Verify GBNF / JSON Schema was transmitted in OpenAI format
	respFormat, ok := receivedPayload["response_format"].(map[string]any)
	if !ok {
		t.Fatalf("expected response_format object in payload: %v", receivedPayload)
	}
	if respFormat["type"] != "json_schema" {
		t.Fatalf("expected response_format type json_schema, got %v", respFormat["type"])
	}
	jsonSchemaObj, ok := respFormat["json_schema"].(map[string]any)
	if !ok || jsonSchemaObj["schema"] == nil {
		t.Fatalf("expected json_schema.schema object, got %v", respFormat)
	}

	// Verify looping penalties are transmitted
	if fp, ok := receivedPayload["frequency_penalty"].(float64); !ok || fp != 0.3 {
		t.Errorf("expected frequency_penalty 0.3, got %v", receivedPayload["frequency_penalty"])
	}
	if pp, ok := receivedPayload["presence_penalty"].(float64); !ok || pp != 0.3 {
		t.Errorf("expected presence_penalty 0.3, got %v", receivedPayload["presence_penalty"])
	}
	if rp, ok := receivedPayload["repeat_penalty"].(float64); !ok || rp != 1.1 {
		t.Errorf("expected repeat_penalty 1.1, got %v", receivedPayload["repeat_penalty"])
	}
}

func TestPrompt_TextTruncation(t *testing.T) {
	ctx := context.Background()
	var capturedPrompt string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages := req["messages"].([]any)
		userMsg := messages[len(messages)-1].(map[string]any)
		capturedPrompt = userMsg["content"].(string)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "ok"}},
			},
		})
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("db open: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "endpoint", server.URL)

	hugePrompt := strings.Repeat("АБВГ ", 2000) // 10,000 characters
	_, err = llm.Prompt(ctx, st, llm.Request{
		Type:   llm.TypeText,
		Prompt: hugePrompt,
	})
	if err != nil {
		t.Fatalf("Prompt error: %v", err)
	}

	if len([]rune(capturedPrompt)) > 4000 {
		t.Fatalf("expected prompt to be truncated <= 4000 runes, got %d", len([]rune(capturedPrompt)))
	}
}
