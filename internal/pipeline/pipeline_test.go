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
		if r.URL.Path == "/decide" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"is_job": map[string]any{"answer": true, "confidence": 0.95},
				},
			})
			return
		}
		if r.URL.Path == "/generate" {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "evaluations") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"text": `{"evaluations":[{"id":"tg:10:1","score":95,"fit_reason":"Great match"}]}`,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": `{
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
	_ = st.SetSetting(ctx, "llmd_endpoint", mockLLM.URL)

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
		if r.URL.Path == "/generate" {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "evaluations") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"text": `{"evaluations":[{"id":"hh:1","score":85,"fit_reason":"ok"}]}`,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": `{"title":"HH Job","company":"HH Co","salary_from":100000,"score":80,"fit_reason":"ok"}`,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockLLM.Close()

	_ = st.SetSetting(ctx, "llmd_endpoint", mockLLM.URL)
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
