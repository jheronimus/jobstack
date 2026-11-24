package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIsTimeToRunDigest(t *testing.T) {
	// 08:00 UTC == 11:00 GMT+3
	atSchedule := time.Date(2026, 8, 20, 8, 0, 15, 0, time.UTC)
	yesterday := time.Date(2026, 8, 19, 8, 0, 0, 0, time.UTC)
	earlierToday := time.Date(2026, 8, 20, 8, 5, 0, 0, time.UTC)
	beforeSchedule := time.Date(2026, 8, 20, 6, 30, 0, 0, time.UTC)
	afterSchedule := time.Date(2026, 8, 20, 11, 30, 0, 0, time.UTC)

	cases := []struct {
		name    string
		now     time.Time
		lastRun *time.Time
		want    bool
	}{
		{"at schedule, last run yesterday", atSchedule, &yesterday, true},
		{"at schedule, already ran today", atSchedule, &earlierToday, false},
		{"before schedule, last run yesterday", beforeSchedule, &yesterday, false},
		{"after schedule catch-up", afterSchedule, &yesterday, true},
		{"after schedule, already ran today", afterSchedule, &earlierToday, false},
		{"at schedule, never ran", atSchedule, nil, true},
		{"before schedule, never ran", beforeSchedule, nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTimeToRunDigest(tc.now, "11:00", tc.lastRun); got != tc.want {
				t.Errorf("IsTimeToRunDigest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseScheduleHHMM(t *testing.T) {
	cases := []struct {
		in      string
		wantH   int
		wantM   int
		wantErr bool
	}{
		{"11:30", 11, 30, false},
		{" 09:05 ", 9, 5, false},
		{"", 0, 0, true},
		{"invalid", 0, 0, true},
		{"25:00", 0, 0, true},
		{"12:60", 0, 0, true},
		{"12", 0, 0, true},
		{"12:34:56", 0, 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			h, m, err := ParseScheduleHHMM(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseScheduleHHMM(%q) err = %v, wantErr %v", tc.in, err, tc.wantErr)
			}
			if !tc.wantErr && (h != tc.wantH || m != tc.wantM) {
				t.Fatalf("ParseScheduleHHMM(%q) = (%d, %d), want (%d, %d)", tc.in, h, m, tc.wantH, tc.wantM)
			}
		})
	}
}

func TestScheduler_DigestDeliveryAndRecovery(t *testing.T) {
	t.Run("delivers eligible jobs on TaskDigest", func(t *testing.T) {
		ctx := t.Context()
		st, err := OpenInMemory(ctx)
		if err != nil {
			t.Fatalf("OpenInMemory: %v", err)
		}
		defer st.Close()

		var sent int
		mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 1}}`))
		}))
		defer mockBot.Close()

		_ = st.SetSetting(ctx, "telegram_token", "test-token")
		_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
		_ = st.SaveJob(ctx, Job{
			AdsID:        "tg:10:1",
			Title:        "Lead PM",
			Employer:     "TestCo",
			WorkMode:     "remote",
			Country:      "Russia",
			Town:         "Moscow",
			IsTargetRole: true,
			IsEligible:   true,
			FitReason:    "Great match",
			Body:         "• Lead product",
			Source:       "telegram",
		})

		sched := NewScheduler(st, CronConfig{TelegramBotBaseURL: mockBot.URL})
		if err := sched.Dispatcher().Run(ctx, TaskDigest); err != nil {
			t.Fatalf("Run(TaskDigest): %v", err)
		}
		if sent == 0 {
			t.Fatal("expected bot sendMessage call")
		}
		if last, err := st.GetLastDigest(ctx); err != nil || last == nil || last.Status != "delivered" {
			t.Fatalf("last digest = (%+v, %v), want delivered", last, err)
		}
	})

	t.Run("delivers pending_delivery digest on recovery", func(t *testing.T) {
		ctx := t.Context()
		st, err := OpenInMemory(ctx)
		if err != nil {
			t.Fatalf("OpenInMemory: %v", err)
		}
		defer st.Close()

		_ = st.SetSetting(ctx, "telegram_token", "test-token")
		_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
		_, _ = st.SaveDigest(ctx, "<b>Delayed Digest Content</b>", "pending_delivery")

		mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
		}))
		defer mockBot.Close()

		sched := NewScheduler(st, CronConfig{TelegramBotBaseURL: mockBot.URL})
		delivered, err := sched.DeliverPendingDigestIfReady(ctx)
		if err != nil || !delivered {
			t.Fatalf("DeliverPendingDigestIfReady = (%v, %v), want (true, nil)", delivered, err)
		}
		if last, _ := st.GetLastDigest(ctx); last == nil || last.Status != "delivered" {
			t.Fatalf("last digest = %+v, want delivered", last)
		}
	})
}
