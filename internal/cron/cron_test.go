package cron_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"jobstack/internal/cron"
	"jobstack/internal/db"
)

func TestOrchestrator_ScheduleMatching(t *testing.T) {
	// 08:00 UTC == 11:00 GMT+3
	atSchedule := time.Date(2026, 8, 20, 8, 0, 15, 0, time.UTC)
	yesterday := time.Date(2026, 8, 19, 8, 0, 0, 0, time.UTC)
	earlierToday := time.Date(2026, 8, 20, 8, 5, 0, 0, time.UTC)
	beforeSchedule := time.Date(2026, 8, 20, 6, 30, 0, 0, time.UTC) // 09:30 GMT+3
	afterSchedule := time.Date(2026, 8, 20, 11, 30, 0, 0, time.UTC)  // 14:30 GMT+3

	// Case 1: Matching 11:00 GMT+3, last scheduled run yesterday -> Should run
	if !cron.IsTimeToRunDigest(atSchedule, "11:00", &yesterday) {
		t.Error("expected digest to trigger at 11:00 GMT+3 when last scheduled run was yesterday")
	}

	// Case 2: Matching 11:00 GMT+3, but already ran scheduled digest today -> Should NOT run
	if cron.IsTimeToRunDigest(atSchedule, "11:00", &earlierToday) {
		t.Error("expected digest to NOT trigger if scheduled digest already ran today")
	}

	// Case 3: Before scheduled time -> Should NOT run
	if cron.IsTimeToRunDigest(beforeSchedule, "11:00", &yesterday) {
		t.Error("expected digest to NOT trigger at 09:30 GMT+3 before 11:00 schedule")
	}

	// Case 4: After scheduled time, woke up late (catch-up) -> Should run
	if !cron.IsTimeToRunDigest(afterSchedule, "11:00", &yesterday) {
		t.Error("expected digest to catch up and trigger at 14:30 GMT+3 if not run yet today")
	}

	// Case 5: After scheduled time, but already ran earlier today -> Should NOT run
	if cron.IsTimeToRunDigest(afterSchedule, "11:00", &earlierToday) {
		t.Error("expected digest to NOT trigger at 14:30 GMT+3 if already ran today")
	}

	// Case 6: No previous scheduled run (nil) at or after schedule -> Should run
	if !cron.IsTimeToRunDigest(atSchedule, "11:00", nil) {
		t.Error("expected digest to trigger at 11:00 GMT+3 when last scheduled run is nil")
	}

	// Case 7: No previous scheduled run (nil) before schedule -> Should NOT run
	if cron.IsTimeToRunDigest(beforeSchedule, "11:00", nil) {
		t.Error("expected digest to NOT trigger before scheduled time even if last run is nil")
	}
}

func TestScheduler_RunPipelineOnce(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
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
	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "mock-llm",
		Endpoint: mockLLM.URL + "/v1",
		Model:    "mock-model",
		APIKey:   "k",
		Priority: 1,
		IsActive: true,
	})

	// 4. Save sample raw ad
	_, _ = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:10:1",
			Fingerprint: "fp_orch_1",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Ищем Lead Product Manager на удаленку в финтех компанию. Зарплата от 300 000 руб."}`,
			PublishedAt: time.Now().UTC(),
		},
	})

	sched := cron.New(st, cron.Config{
		TelegramBotBaseURL: mockBot.URL,
	})

	// 5. Run full pipeline once
	err = sched.RunPipelineOnce(ctx)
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
