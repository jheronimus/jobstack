package llm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/llm"
	"jobstack/internal/model"
)

func setupTestStore(t *testing.T, endpoint string) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	if err := st.SetSetting(ctx, "endpoint", endpoint); err != nil {
		t.Fatalf("set setting failed: %v", err)
	}
	return st
}

func TestExtractJob(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"is_job":true,"title":"Product Manager","company":"Yandex","work_mode":"remote","summary":"• Lead product squad"}`,
					},
				},
			},
		})
	}))
	defer srv.Close()

	st := setupTestStore(t, srv.URL)
	extracted, err := llm.ExtractJob(ctx, st, "Ищем Product Manager в Яндекс...", "", "")
	if err != nil {
		t.Fatalf("ExtractJob failed: %v", err)
	}
	if !extracted.IsJob || extracted.Title != "Product Manager" || extracted.Company != "Yandex" {
		t.Errorf("unexpected extracted job: %+v", extracted)
	}

	// Test with hints (preserves provided title and company)
	hinted, err := llm.ExtractJob(ctx, st, "Описание вакансии...", "Senior PM", "Ozon")
	if err != nil {
		t.Fatalf("ExtractJob with hints failed: %v", err)
	}
	if !hinted.IsJob || hinted.Title != "Senior PM" || hinted.Company != "Ozon" || hinted.WorkMode != "remote" {
		t.Errorf("unexpected hinted job: %+v", hinted)
	}
}

func TestRankJob(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"fit_reason":"Отличный продукт"}`,
					},
				},
			},
		})
	}))
	defer srv.Close()

	st := setupTestStore(t, srv.URL)
	ranking, err := llm.RankJob(ctx, st, model.Job{
		AdsID:    "tg:100:1",
		Title:    "Senior PM",
		Employer: "Acme",
		Body:     "Description",
	})
	if err != nil {
		t.Fatalf("RankJob failed: %v", err)
	}
	if ranking.Score != 90 || ranking.FitReason != "Отличный продукт" {
		t.Errorf("unexpected ranking: %+v", ranking)
	}
}
