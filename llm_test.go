package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

	if err := EvaluateJob(ctx, st, &job); err != nil {
		t.Fatalf("EvaluateJob failed: %v", err)
	}
	if !job.IsEligible {
		t.Fatalf("expected eligible job, got %+v", job)
	}
	if job.Country != "Россия" || job.Town != "Москва" {
		t.Fatalf("unexpected country/town: %s/%s", job.Country, job.Town)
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

	if err := EvaluateJob(ctx, st, &job); err != nil {
		t.Fatalf("EvaluateJob failed: %v", err)
	}
	if job.IsEligible {
		t.Fatalf("expected ineligible foreign job, got eligible: %+v", job)
	}
}

func TestLLM_ExtractJob(t *testing.T) {
	extractJSON := `{
		"is_job": true,
		"title": "Product Owner",
		"company": "T-Bank",
		"work_mode": "remote",
		"country": "Россия",
		"town": "Москва",
		"summary": "• Управление бэклогом продукта\n• Проведение CustDev\n• Анализ метрик"
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": extractJSON}},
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

	// Test without hints
	res, err := ExtractJob(ctx, st, "Ищем Product Owner в Т-Банк на удаленку...", "", "")
	if err != nil {
		t.Fatalf("ExtractJob without hints failed: %v", err)
	}
	if !res.IsJob || res.Title != "Product Owner" || res.WorkMode != "remote" {
		t.Fatalf("unexpected extract result: %+v", res)
	}
	if res.Summary == "" {
		t.Fatalf("expected non-empty summary")
	}

	// Test with hints (preserves hinted title and company)
	hinted, err := ExtractJob(ctx, st, "Описание вакансии...", "Senior PO", "Tinkoff")
	if err != nil {
		t.Fatalf("ExtractJob with hints failed: %v", err)
	}
	if hinted.Title != "Senior PO" || hinted.Company != "Tinkoff" {
		t.Fatalf("expected preserved hints, got: %s / %s", hinted.Title, hinted.Company)
	}
}

func TestLLM_ExtractJob_ResumeNonJob(t *testing.T) {
	resumeJSON := `{
		"is_job": false,
		"title": "Руководитель отдела маркетинга",
		"company": "",
		"work_mode": "remote",
		"country": "Россия",
		"town": "Москва",
		"summary": "Ищу работу маркетолога..."
	}`

	var receivedSystemPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if first, ok := msgs[0].(map[string]any); ok {
				receivedSystemPrompt, _ = first["content"].(string)
			}
		}
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": resumeJSON}},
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

	res, err := ExtractJob(ctx, st, "Резюме: Руководитель маркетинга. Ищу работу...", "", "")
	if err != nil {
		t.Fatalf("ExtractJob on resume failed: %v", err)
	}
	if res.IsJob {
		t.Fatalf("expected is_job=false for resume, got true")
	}
	if !strings.Contains(receivedSystemPrompt, "резюме соискателя") {
		t.Fatalf("expected system prompt to mention resume filtering, got: %s", receivedSystemPrompt)
	}
}

func TestLLM_SplitDigest(t *testing.T) {
	splitJSON := `{
		"vacancies": [
			{"title": "Product Analyst", "text": "Product Analyst at X5", "url": "https://h.careers/1"},
			{"title": "Marketing Lead", "text": "Marketing Lead at Ozon", "url": "https://h.careers/2"}
		]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": splitJSON}},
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

	vacancies, err := SplitDigest(ctx, st, "Подборка:\n1. Product Analyst...\n2. Marketing Lead...")
	if err != nil {
		t.Fatalf("SplitDigest failed: %v", err)
	}
	if len(vacancies) != 2 {
		t.Fatalf("expected 2 vacancies, got %d", len(vacancies))
	}
	if vacancies[0].Title != "Product Analyst" || vacancies[1].Title != "Marketing Lead" {
		t.Fatalf("unexpected vacancy titles: %+v", vacancies)
	}
}

func TestLLM_UnloadModels(t *testing.T) {
	var requestedModels []string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/models/unload" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var req map[string]string
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requestedModels = append(requestedModels, req["model"])
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	_ = st.SetSetting(ctx, "endpoint", srv.URL)
	_ = st.SetSetting(ctx, "system1_model", "test-model-1")
	_ = st.SetSetting(ctx, "system2_model", "test-model-2")

	UnloadModels(ctx, st)

	mu.Lock()
	defer mu.Unlock()
	if len(requestedModels) != 2 || requestedModels[0] != "test-model-1" || requestedModels[1] != "test-model-2" {
		t.Fatalf("unexpected requested models: %v", requestedModels)
	}
}

func TestLLM_UnloadModels_Defaults(t *testing.T) {
	var requestedModels []string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/unload" {
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			requestedModels = append(requestedModels, req["model"])
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	_ = st.SetSetting(ctx, "endpoint", srv.URL)

	UnloadModels(ctx, st)

	mu.Lock()
	defer mu.Unlock()
	if len(requestedModels) != 2 || requestedModels[0] != "laya" || requestedModels[1] != "qwen" {
		t.Fatalf("unexpected requested default models: %v", requestedModels)
	}
}

func TestLLM_UnloadModels_EmptyEndpoint(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	// Should not panic or err when endpoint is unconfigured
	UnloadModels(ctx, st)
	UnloadModels(ctx, nil)
}

func TestLLM_EmptySystem2Response(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "   "}},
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

	_, err = ExtractJob(ctx, st, "Some vacancy text", "", "")
	if err == nil {
		t.Fatal("expected error on empty system 2 response, got nil")
	}
	if !strings.Contains(err.Error(), "system 2 returned empty completion") {
		t.Fatalf("expected clear empty error message, got: %v", err)
	}
}
