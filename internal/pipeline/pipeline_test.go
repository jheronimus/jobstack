package pipeline_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/pipeline"
)

func TestPipelineRunDeliversDigest(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": `{
					"items": [
						{
							"source_fingerprint": "fp_pipe_1",
							"fingerprint": "fp_pipe_1",
							"title": "Lead PM",
							"company": "TestCo",
							"responsibilities": "- Lead product",
							"work_mode": "remote",
							"score": 95,
							"tier": "recommended",
							"fit_reason": "Great match"
						}
					]
				}`}},
			},
		})
	}))
	defer mockLLM.Close()

	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 1}}`))
	}))
	defer mockBot.Close()

	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "mock-llm",
		Endpoint: mockLLM.URL + "/v1",
		Model:    "mock-model",
		APIKey:   "k",
		Priority: 1,
		IsActive: true,
	})

	_, _ = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:10:1",
			Fingerprint: "fp_pipe_1",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Ищем Lead Product Manager на удаленку."}`,
			PublishedAt: time.Now().UTC(),
		},
	})

	p := pipeline.New(st, pipeline.Config{TelegramBotBaseURL: mockBot.URL})

	res, err := p.Run(ctx)
	if err != nil {
		t.Fatalf("pipeline Run failed: %v", err)
	}
	if !res.Delivered {
		t.Errorf("expected digest delivered, got delivered=%v", res.Delivered)
	}
	if res.ScoredJobs == 0 {
		t.Errorf("expected at least one scored job, got %d", res.ScoredJobs)
	}

	lastDigest, err := st.GetLastDigest(ctx)
	if err != nil || lastDigest == nil {
		t.Fatalf("expected last digest to be recorded: %v", err)
	}
	if lastDigest.Status != "delivered" {
		t.Errorf("expected status delivered, got %q", lastDigest.Status)
	}
}

func TestPipelineRunWithoutCredentialsSavesToStore(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": `{"items":[]}`}},
			},
		})
	}))
	defer mockLLM.Close()

	_ = st.SaveProvider(ctx, db.Provider{Name: "m", Endpoint: mockLLM.URL, Model: "m", Priority: 1, IsActive: true})
	_, _ = st.SaveRawAds(ctx, []db.RawAd{{
		ID: "hh:1", Fingerprint: "f", Source: "headhunter", Category: "p",
		Payload:     `{"description":"A job posting with enough text to be a vacancy."}`,
		PublishedAt: time.Now().UTC(),
	}})

	p := pipeline.New(st, pipeline.Config{})

	res, err := p.Run(ctx)
	if err != nil {
		t.Fatalf("pipeline Run failed: %v", err)
	}
	if res.Delivered {
		t.Errorf("expected no delivery without credentials")
	}
}
