package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLLM_HealthCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx := context.Background()
	status := CheckLLMHealth(ctx, srv.URL)
	if !status.IsHealthy || !status.IsConfigured {
		t.Fatalf("expected healthy status, got %+v", status)
	}
}

func TestLLM_EvaluateJob(t *testing.T) {
	evalJSON := `{
		"is_target_role": true,
		"is_engineering": false,
		"is_entry_level": false,
		"country": "Россия",
		"town": "Москва",
		"work_mode": "hybrid",
		"fit_reason": "Отличная позиция для Product Lead"
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": evalJSON}},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	_ = st.SetSetting(ctx, "endpoint", srv.URL)

	job := Job{
		AdsID:    "hh:555",
		Title:    "Product Lead",
		Employer: "Yandex",
		Body:     "Lead the team",
	}

	eval, err := EvaluateJob(ctx, st, job)
	if err != nil {
		t.Fatalf("EvaluateJob failed: %v", err)
	}
	if !eval.IsEligible {
		t.Fatalf("expected eligible job, got %+v", eval)
	}
	if eval.Country != "Россия" || eval.Town != "Москва" {
		t.Fatalf("unexpected country/town: %s/%s", eval.Country, eval.Town)
	}
}

func TestLLM_EvaluateJob_DropForeign(t *testing.T) {
	evalJSON := `{
		"is_target_role": true,
		"is_engineering": false,
		"is_entry_level": false,
		"country": "Cyprus",
		"town": "Limassol",
		"work_mode": "remote",
		"fit_reason": "Отличный продукт, но за пределами РФ"
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": evalJSON}},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	_ = st.SetSetting(ctx, "endpoint", srv.URL)

	job := Job{
		AdsID:    "hh:777",
		Title:    "Head of Marketing",
		Employer: "Exness",
		Body:     "Lead marketing globally",
	}

	eval, err := EvaluateJob(ctx, st, job)
	if err != nil {
		t.Fatalf("EvaluateJob failed: %v", err)
	}
	if eval.IsEligible {
		t.Fatalf("expected ineligible foreign job, got eligible: %+v", eval)
	}
}

