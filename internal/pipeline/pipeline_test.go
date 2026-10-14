package pipeline_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
						{
							"message": map[string]any{
								"content": `{"evaluations":[{"id":"tg:10:1","score":95,"fit_reason":"Great match"}]}`,
							},
						},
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

	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 1}}`))
	}))
	defer mockBot.Close()

	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)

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
		if r.URL.Path == "/decide" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"is_job": map[string]any{"answer": true, "confidence": 0.95},
				},
			})
			return
		}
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
						{"message": map[string]any{"content": `{"evaluations":[{"id":"hh:1","score":85,"fit_reason":"ok"}]}`}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"title":"HH Job","company":"HH Co","salary_from":100000,"score":80,"fit_reason":"ok"}`}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)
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

func TestPipelineDeliveryFailureLeavesPendingDigest(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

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
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"title":"PM","company":"Co","score":90,"fit_reason":"good"}`}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	var failDelivery bool
	mockBot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failDelivery {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 100}}`))
	}))
	defer mockBot.Close()

	_ = st.SetSetting(ctx, "telegram_token", "test-token")
	_ = st.SetSetting(ctx, "telegram_chat_id", "123456")
	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)

	_, _ = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:20:1",
			Fingerprint: "fp_pipe_2",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Looking for Product Lead remote."}`,
			PublishedAt: time.Now().UTC(),
		},
	})

	p := pipeline.New(st, pipeline.Config{TelegramBotBaseURL: mockBot.URL})

	// 1. Simulate failure during delivery
	failDelivery = true
	res, err := p.Run(ctx)
	if err == nil {
		t.Fatal("expected Run to fail when telegram returns error")
	}
	if res.Delivered {
		t.Error("expected Delivered to be false")
	}

	// Verify digest is in pending_delivery status in SQLite
	pending, err := st.GetPendingDigest(ctx)
	if err != nil {
		t.Fatalf("GetPendingDigest failed: %v", err)
	}
	if pending == nil || pending.Status != "pending_delivery" {
		t.Fatalf("expected digest in pending_delivery status, got %+v", pending)
	}

	// 2. Recovery: Telegram server becomes healthy
	failDelivery = false
	if err := p.DeliverPendingDigest(ctx, pending); err != nil {
		t.Fatalf("DeliverPendingDigest failed on recovery: %v", err)
	}

	// Verify status updated to delivered
	pendingAfter, err := st.GetPendingDigest(ctx)
	if err != nil {
		t.Fatalf("GetPendingDigest after delivery failed: %v", err)
	}
	if pendingAfter != nil {
		t.Errorf("expected no pending digest after recovery delivery, got %+v", pendingAfter)
	}

	last, _ := st.GetLastDigest(ctx)
	if last == nil || last.Status != "delivered" {
		t.Errorf("expected delivered status, got %+v", last)
	}
}
