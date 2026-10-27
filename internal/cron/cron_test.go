package cron_test

import (
	"jobstack/internal/model"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

	// 1. Mock LLM server
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/systemone" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"is_job": map[string]any{"type": "noul", "probability": 0.95},
				},
			})
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "evaluations") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{
						{"message": map[string]any{"content": `{"evaluations":[{"id":"tg:10:1","score":95,"fit_reason":"Great match"}]}`}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": `{
								"title": "Lead PM",
								"company": "TestCo",
								"salary_from": 300000,
								"salary_to": 400000,
								"currency": "RUB",
								"work_mode": "remote",
								"summary": "- Lead product",
								"score": 95,
								"fit_reason": "Great match"
							}`,
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	// 2. Mock Telegram bot server
	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 1}}`))
	}))
	defer mockBot.Close()

	// 3. Setup settings in store
	_ = st.SetSetting(ctx, "schedule", "11:00")
	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)

	// 4. Save sample raw ad
	_, _ = st.SaveRawAds(ctx, []model.RawAd{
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
	err = sched.Dispatcher().Run(ctx, cron.TaskDigest)
	if err != nil {
		t.Fatalf("Run TaskDigest failed: %v", err)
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

func TestScheduler_DeliversPendingDigestOnRecovery(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")

	// 1. Save a pending digest
	digestID, err := st.SaveDigest(ctx, "<b>Delayed Digest Content</b>", "pending_delivery")
	if err != nil {
		t.Fatalf("SaveDigest failed: %v", err)
	}

	// 2. Mock bot server starts healthy
	var botDelivered bool
	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/bottest-token/sendMessage" {
			botDelivered = true
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockBot.Close()

	sched := cron.New(st, cron.Config{
		TelegramBotBaseURL: mockBot.URL,
	})

	// 3. Trigger catchup delivery
	delivered, err := sched.DeliverPendingDigestIfReady(ctx)
	if err != nil {
		t.Fatalf("DeliverPendingDigestIfReady failed: %v", err)
	}
	if !delivered {
		t.Fatal("expected digest to be delivered")
	}
	if !botDelivered {
		t.Fatal("expected bot to receive sendMessage request")
	}

	// Verify status in DB is now delivered
	d, err := st.GetDigestByID(ctx, digestID)
	if err != nil || d == nil {
		t.Fatalf("expected digest in DB: %v", err)
	}
	if d.Status != "delivered" {
		t.Errorf("expected status 'delivered', got %q", d.Status)
	}
}

func TestDispatcher_MutualExclusionAndLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	sched := cron.New(st, cron.Config{})
	disp := sched.Dispatcher()

	// 1. Unknown task returns error
	if err := disp.Run(ctx, "nonexistent"); err == nil {
		t.Error("expected error for nonexistent task, got nil")
	}

	// 2. Running hh_raise with empty cookies succeeds (no-op)
	if err := disp.Run(ctx, cron.TaskHHRaise); err != nil {
		t.Fatalf("run hh_raise with empty cookies failed: %v", err)
	}

	// 3. Concurrency check: Trigger hh_raise
	if err := disp.Trigger(cron.TaskHHRaise); err != nil {
		t.Fatalf("trigger hh_raise failed: %v", err)
	}

	// Wait for background task to complete before closing DB
	for i := 0; i < 50; i++ {
		if !disp.IsRunning(cron.TaskHHRaise) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

