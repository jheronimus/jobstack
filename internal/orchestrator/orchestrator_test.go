package orchestrator_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"jobstack/internal/orchestrator"
	"jobstack/internal/store"
)

func TestOrchestrator_ScheduleMatching(t *testing.T) {
	now := time.Date(2026, 8, 20, 11, 0, 15, 0, time.UTC)
	yesterday := time.Date(2026, 8, 19, 11, 0, 0, 0, time.UTC)
	tenMinutesAgo := time.Date(2026, 8, 20, 10, 50, 0, 0, time.UTC)

	// Case 1: Matching schedule time, last run yesterday -> Should run
	if !orchestrator.IsTimeToRunDigest(now, "11:00", &yesterday) {
		t.Error("expected digest to trigger at 11:00 when last run was yesterday")
	}

	// Case 2: Matching schedule time, but ran 10 min ago -> Should NOT run
	if orchestrator.IsTimeToRunDigest(now, "11:00", &tenMinutesAgo) {
		t.Error("expected digest to NOT trigger if already run 10 min ago")
	}

	// Case 3: Different time -> Should NOT run
	otherTime := time.Date(2026, 8, 20, 14, 30, 0, 0, time.UTC)
	if orchestrator.IsTimeToRunDigest(otherTime, "11:00", &yesterday) {
		t.Error("expected digest to NOT trigger at 14:30 when scheduled for 11:00")
	}
}

func TestOrchestrator_RunPipelineOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 1. Mock LLM server (normalizer + classifier)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{
							"items": [
								{
									"source_fingerprint": "fp_orch_1",
									"fingerprint": "fp_orch_1",
									"title": "Lead PM",
									"company": "TestCo",
									"responsibilities": "- Lead product",
									"work_mode": "remote",
									"score": 95,
									"tier": "recommended",
									"fit_reason": "Great match"
								}
							]
						}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockLLM.Close()

	// 2. Mock Telegram bot server
	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 1}}`))
	}))
	defer mockBot.Close()

	// 3. Setup settings & provider in store
	_ = st.SetSetting(ctx, "schedule", "11:00")
	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SaveProvider(ctx, store.Provider{
		Name:     "mock-llm",
		Endpoint: mockLLM.URL + "/v1",
		Model:    "mock-model",
		APIKey:   "k",
		Priority: 1,
		IsActive: true,
	})

	// 4. Save sample raw ad
	_, _ = st.SaveRawAds(ctx, []store.RawAd{
		{
			ID:          "tg:10:1",
			Fingerprint: "fp_orch_1",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Ищем Lead Product Manager на удаленку в финтех компанию. Зарплата от 300 000 руб."}`,
			PublishedAt: time.Now().UTC(),
		},
	})

	orch := orchestrator.New(st, orchestrator.Config{
		TelegramBotBaseURL: mockBot.URL,
	})

	// 5. Run full pipeline once
	err = orch.RunPipelineOnce(ctx)
	if err != nil {
		t.Fatalf("RunPipelineOnce failed: %v", err)
	}

	// Verify digest created and recorded
	lastDigest, err := st.GetLastDigest(ctx)
	if err != nil || lastDigest == nil {
		t.Fatalf("expected last digest to be created: %v", err)
	}

	if lastDigest.Status != "delivered" {
		t.Errorf("expected status 'delivered', got %q", lastDigest.Status)
	}
}
