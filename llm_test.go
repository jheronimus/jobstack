package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func newMockLLMServer(t *testing.T, content string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		})
	}))
}

func TestCheckLLMHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	status := CheckLLMHealth(t.Context(), srv.URL)
	if !status.IsHealthy || !status.IsConfigured {
		t.Fatalf("CheckLLMHealth = %+v, want healthy & configured", status)
	}
}

func TestEvaluateJob(t *testing.T) {
	cases := []struct {
		name         string
		evalJSON     string
		wantEligible bool
		wantCountry  string
		wantTown     string
	}{
		{
			name:         "eligible moscow hybrid",
			evalJSON:     `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"country":"Россия","town":"Москва","work_mode":"hybrid","fit_reason":"Match"}`,
			wantEligible: true,
			wantCountry:  "Россия",
			wantTown:     "Москва",
		},
		{
			name:         "drops foreign remote",
			evalJSON:     `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"country":"Cyprus","town":"Limassol","work_mode":"remote","fit_reason":"Foreign"}`,
			wantEligible: false,
			wantCountry:  "Cyprus",
			wantTown:     "Limassol",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newMockLLMServer(t, tc.evalJSON)
			defer srv.Close()

			ctx := t.Context()
			st, err := OpenInMemory(ctx)
			if err != nil {
				t.Fatalf("OpenInMemory: %v", err)
			}
			defer st.Close()
			_ = st.SetSetting(ctx, "endpoint", srv.URL)

			job := Job{AdsID: "hh:555", Title: "Product Lead", Employer: "Yandex", Body: "Lead the team"}
			if err := EvaluateJob(ctx, st, &job); err != nil {
				t.Fatalf("EvaluateJob: %v", err)
			}
			if job.IsEligible != tc.wantEligible || job.Country != tc.wantCountry || job.Town != tc.wantTown {
				t.Fatalf("got eligible=%v country=%q town=%q, want eligible=%v country=%q town=%q",
					job.IsEligible, job.Country, job.Town, tc.wantEligible, tc.wantCountry, tc.wantTown)
			}
		})
	}
}

func TestExtractJob(t *testing.T) {
	cases := []struct {
		name        string
		respContent string
		hintTitle   string
		hintCompany string
		wantIsJob   bool
		wantTitle   string
		wantCompany string
		wantErr     error
	}{
		{
			name:        "extracts job fields",
			respContent: `{"is_job":true,"title":"Product Owner","company":"T-Bank","work_mode":"remote","country":"Россия","town":"Москва","summary":"• CustDev"}`,
			wantIsJob:   true,
			wantTitle:   "Product Owner",
			wantCompany: "T-Bank",
		},
		{
			name:        "preserves title and company hints",
			respContent: `{"is_job":true,"title":"Ignored","company":"Ignored","work_mode":"remote","country":"Россия","town":"Москва","summary":"• CustDev"}`,
			hintTitle:   "Senior PO",
			hintCompany: "Tinkoff",
			wantIsJob:   true,
			wantTitle:   "Senior PO",
			wantCompany: "Tinkoff",
		},
		{
			name:        "marks resume as non-job",
			respContent: `{"is_job":false,"title":"CMO","company":"","work_mode":"remote","country":"Россия","town":"Москва","summary":"Ищу работу"}`,
			wantIsJob:   false,
			wantTitle:   "CMO",
		},
		{
			name:        "empty completion returns ErrEmptyCompletion",
			respContent: "   ",
			wantErr:     ErrEmptyCompletion,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newMockLLMServer(t, tc.respContent)
			defer srv.Close()

			ctx := t.Context()
			st, err := OpenInMemory(ctx)
			if err != nil {
				t.Fatalf("OpenInMemory: %v", err)
			}
			defer st.Close()
			_ = st.SetSetting(ctx, "endpoint", srv.URL)

			res, err := ExtractJob(ctx, st, "Vacancy or resume text", tc.hintTitle, tc.hintCompany)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ExtractJob: %v", err)
			}
			if res.IsJob != tc.wantIsJob || res.Title != tc.wantTitle || res.Company != tc.wantCompany {
				t.Fatalf("got %+v, want is_job=%v title=%q company=%q", res, tc.wantIsJob, tc.wantTitle, tc.wantCompany)
			}
		})
	}
}

func TestSplitDigest(t *testing.T) {
	splitJSON := `{"vacancies":[{"title":"Product Analyst","text":"Product Analyst at X5","url":"https://h.careers/1"},{"title":"Marketing Lead","text":"Marketing Lead at Ozon","url":"https://h.careers/2"}]}`
	srv := newMockLLMServer(t, splitJSON)
	defer srv.Close()

	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()
	_ = st.SetSetting(ctx, "endpoint", srv.URL)

	vacancies, err := SplitDigest(ctx, st, "Подборка:\n1. Product Analyst...\n2. Marketing Lead...")
	if err != nil {
		t.Fatalf("SplitDigest: %v", err)
	}
	if len(vacancies) != 2 || vacancies[0].Title != "Product Analyst" || vacancies[1].Title != "Marketing Lead" {
		t.Fatalf("vacancies = %+v", vacancies)
	}
}

func TestUnloadModels(t *testing.T) {
	cases := []struct {
		name       string
		s1, s2     string
		wantModels []string
	}{
		{"custom models", "test-model-1", "test-model-2", []string{"test-model-1", "test-model-2"}},
		{"default models", "", "", []string{"laya", "qwen"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requested []string
			var mu sync.Mutex
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/models/unload" {
					var req map[string]string
					_ = json.NewDecoder(r.Body).Decode(&req)
					mu.Lock()
					requested = append(requested, req["model"])
					mu.Unlock()
					_, _ = w.Write([]byte(`{"success":true}`))
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			ctx := t.Context()
			st, err := OpenInMemory(ctx)
			if err != nil {
				t.Fatalf("OpenInMemory: %v", err)
			}
			defer st.Close()

			_ = st.SetSetting(ctx, "endpoint", srv.URL)
			if tc.s1 != "" {
				_ = st.SetSetting(ctx, "system1_model", tc.s1)
			}
			if tc.s2 != "" {
				_ = st.SetSetting(ctx, "system2_model", tc.s2)
			}

			UnloadModels(ctx, st)

			mu.Lock()
			defer mu.Unlock()
			if len(requested) != len(tc.wantModels) || requested[0] != tc.wantModels[0] || requested[1] != tc.wantModels[1] {
				t.Fatalf("requested = %v, want %v", requested, tc.wantModels)
			}
		})
	}

	t.Run("empty endpoint and nil store are no-ops", func(t *testing.T) {
		ctx := t.Context()
		st, err := OpenInMemory(ctx)
		if err != nil {
			t.Fatalf("OpenInMemory: %v", err)
		}
		defer st.Close()
		UnloadModels(ctx, st)
		UnloadModels(ctx, nil)
	})
}
