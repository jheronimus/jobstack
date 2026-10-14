package rank_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/rank"
)

func setupClassifierTestStore(t *testing.T, mockURL string) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}

	_ = st.SetSetting(ctx, "endpoint", mockURL)
	_ = st.SetSetting(ctx, "ai_look_for", "Product Manager, Head of Product, Fintech")
	_ = st.SetSetting(ctx, "ai_avoid", "Software Engineering, DevOps, QA")
	_ = st.SetSetting(ctx, "ai_min_score", "70")

	return st
}

func TestClassifyJobs_MockLLMSuccess(t *testing.T) {
	ctx := context.Background()

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/chat/completions" {
			resp := map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": `{
								"evaluations": [
									{
										"id": "tg:101:1",
										"score": 90,
										"fit_reason": "Сильное совпадение по роли Lead PM в финтех, удаленка."
									},
									{
										"id": "tg:101:2",
										"score": 70,
										"fit_reason": "Подходящий стек, но требуется частичный офис."
									},
									{
										"id": "tg:101:3",
										"score": 30,
										"fit_reason": "Не профильная позиция (Junior QA)."
									}
								]
							}`,
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockServer.Close()

	st := setupClassifierTestStore(t, mockServer.URL)
	defer func() { _ = st.Close() }()

	jobs := []db.Job{
		{
			AdsID:    "tg:101:1",
			Title:    "Lead Product Manager",
			Employer: "Fintech App",
			WorkMode: "remote",
			Salary:   "300 000 ₽",
			Body:     "- Lead team\n- Drive roadmap",
		},
		{
			AdsID:    "tg:101:2",
			Title:    "Product Manager",
			Employer: "Bank Inc",
			WorkMode: "hybrid",
			Salary:   "220 000 ₽",
			Body:     "- Manage features",
		},
		{
			AdsID:    "tg:101:3",
			Title:    "Junior QA Engineer",
			Employer: "Agency",
			WorkMode: "remote",
			Salary:   "80 000 ₽",
			Body:     "- Manual testing",
		},
	}

	cls := rank.New(st)
	scoredJobs, err := cls.ClassifyJobs(ctx, jobs)
	if err != nil {
		t.Fatalf("ClassifyJobs failed: %v", err)
	}

	if len(scoredJobs) != 2 {
		t.Fatalf("expected 2 scored matching jobs (score >= 70), got %d", len(scoredJobs))
	}

	if scoredJobs[0].AdsID != "tg:101:1" || scoredJobs[0].ScoreVal() != 90 {
		t.Errorf("expected first job tg:101:1 with score 90, got: %+v", scoredJobs[0])
	}
	if scoredJobs[1].AdsID != "tg:101:2" || scoredJobs[1].ScoreVal() != 70 {
		t.Errorf("expected second job tg:101:2 with score 70, got: %+v", scoredJobs[1])
	}
}

func TestClassifyJobs_DaemonError(t *testing.T) {
	ctx := context.Background()

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Inference error", http.StatusInternalServerError)
	}))
	defer mockServer.Close()

	st := setupClassifierTestStore(t, mockServer.URL)
	defer func() { _ = st.Close() }()

	cls := rank.New(st)
	scored, err := cls.ClassifyJobs(ctx, []db.Job{
		{
			AdsID:    "tg:201:1",
			Title:    "Product Director",
			Employer: "Tech",
			Body:     "Lead org",
		},
	})
	if err != nil {
		t.Fatalf("unexpected fatal error: %v", err)
	}

	if len(scored) != 0 {
		t.Errorf("expected 0 scored on error, got %+v", scored)
	}
}
