package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOrchestrator_ScheduleMatching(t *testing.T) {
	// 08:00 UTC == 11:00 GMT+3
	atSchedule := time.Date(2026, 8, 20, 8, 0, 15, 0, time.UTC)
	yesterday := time.Date(2026, 8, 19, 8, 0, 0, 0, time.UTC)
	earlierToday := time.Date(2026, 8, 20, 8, 5, 0, 0, time.UTC)
	beforeSchedule := time.Date(2026, 8, 20, 6, 30, 0, 0, time.UTC) // 09:30 GMT+3
	afterSchedule := time.Date(2026, 8, 20, 11, 30, 0, 0, time.UTC) // 14:30 GMT+3

	// Case 1: Matching 11:00 GMT+3, last scheduled run yesterday -> Should run
	if !IsTimeToRunDigest(atSchedule, "11:00", &yesterday) {
		t.Error("expected digest to trigger at 11:00 GMT+3 when last scheduled run was yesterday")
	}

	// Case 2: Matching 11:00 GMT+3, but already ran scheduled digest today -> Should NOT run
	if IsTimeToRunDigest(atSchedule, "11:00", &earlierToday) {
		t.Error("expected digest to NOT trigger if scheduled digest already ran today")
	}

	// Case 3: Before scheduled time -> Should NOT run
	if IsTimeToRunDigest(beforeSchedule, "11:00", &yesterday) {
		t.Error("expected digest to NOT trigger at 09:30 GMT+3 before 11:00 schedule")
	}

	// Case 4: After scheduled time, woke up late (catch-up) -> Should run
	if !IsTimeToRunDigest(afterSchedule, "11:00", &yesterday) {
		t.Error("expected digest to catch up and trigger at 14:30 GMT+3 if not run yet today")
	}

	// Case 5: After scheduled time, but already ran earlier today -> Should NOT run
	if IsTimeToRunDigest(afterSchedule, "11:00", &earlierToday) {
		t.Error("expected digest to NOT trigger at 14:30 GMT+3 if already ran today")
	}

	// Case 6: No previous scheduled run (nil) at or after schedule -> Should run
	if !IsTimeToRunDigest(atSchedule, "11:00", nil) {
		t.Error("expected digest to trigger at 11:00 GMT+3 when last scheduled run is nil")
	}

	// Case 7: No previous scheduled run (nil) before schedule -> Should NOT run
	if IsTimeToRunDigest(beforeSchedule, "11:00", nil) {
		t.Error("expected digest to NOT trigger before scheduled time even if last run is nil")
	}
}

func TestScheduler_RunPipelineOnce(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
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
			if strings.Contains(string(body), "country") || strings.Contains(string(body), "eval") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{
						{"message": map[string]any{"content": `{"country":"Russia","town":"Moscow","work_mode":"remote","is_target_role":true,"is_engineering":false,"is_entry_level":false,"is_eligible":true,"fit_reason":"Great match"}`}},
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
								"work_mode": "remote",
								"summary": "- Lead product"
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

	_ = st.SetSetting(ctx, "schedule", "11:00")
	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)

	// Save an eligible job to deliver
	job := Job{
		AdsID:        "tg:10:1",
		Title:        "Lead PM",
		Employer:     "TestCo",
		WorkMode:     "remote",
		Country:      "Russia",
		Town:         "Moscow",
		IsTargetRole: true,
		IsEligible:   true,
		FitReason:    "Great match",
		Body:         "- Lead product",
		Source:       "telegram",
	}
	_ = st.SaveJob(ctx, job)

	sched := NewScheduler(st, CronConfig{
		TelegramBotBaseURL: mockBot.URL,
	})

	err = sched.Dispatcher().Run(ctx, TaskDigest)
	if err != nil {
		t.Fatalf("Run TaskDigest failed: %v", err)
	}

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
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")

	_, err = st.SaveDigest(ctx, "<b>Delayed Digest Content</b>", "pending_delivery")
	if err != nil {
		t.Fatalf("SaveDigest failed: %v", err)
	}

	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/bottest-token/sendMessage" {
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockBot.Close()

	sched := NewScheduler(st, CronConfig{
		TelegramBotBaseURL: mockBot.URL,
	})

	delivered, err := sched.DeliverPendingDigestIfReady(ctx)
	if err != nil {
		t.Fatalf("DeliverPendingDigestIfReady failed: %v", err)
	}
	if !delivered {
		t.Error("expected delivered=true")
	}

	lastDigest, err := st.GetLastDigest(ctx)
	if err != nil || lastDigest == nil {
		t.Fatalf("GetLastDigest: %v", err)
	}
	if lastDigest.Status != "delivered" {
		t.Errorf("expected status 'delivered', got %q", lastDigest.Status)
	}
}

func TestParseScheduleHHMM(t *testing.T) {
	h, m, err := ParseScheduleHHMM("11:30")
	if err != nil || h != 11 || m != 30 {
		t.Fatalf("ParseScheduleHHMM('11:30') = (%d, %d, %v), want (11, 30, nil)", h, m, err)
	}

	h, m, err = ParseScheduleHHMM(" 09:05 ")
	if err != nil || h != 9 || m != 5 {
		t.Fatalf("ParseScheduleHHMM(' 09:05 ') = (%d, %d, %v), want (9, 5, nil)", h, m, err)
	}

	for _, bad := range []string{"", "invalid", "25:00", "12:60", "12", "12:34:56"} {
		if _, _, err := ParseScheduleHHMM(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}
