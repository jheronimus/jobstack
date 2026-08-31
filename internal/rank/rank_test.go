package rank_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

	_ = st.SetSetting(ctx, "target_roles", "Product Manager, Head of Product")
	_ = st.SetSetting(ctx, "target_domains", "Fintech, SaaS")
	_ = st.SetSetting(ctx, "min_salary", "200000")
	_ = st.SetSetting(ctx, "work_mode", "remote")
	_ = st.SetSetting(ctx, "classification_prompt", "Score jobs against criteria")

	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "mock-primary",
		Endpoint: mockURL + "/v1",
		Model:    "mock-model",
		APIKey:   "test-key",
		Priority: 1,
		IsActive: true,
	})

	return st
}

func TestClassifyJobs_MockLLMSuccess(t *testing.T) {
	ctx := context.Background()

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{
							"evaluations": [
								{
									"ads_id": "tg:101:1",
									"score": 90,
									"fit_reason": "Сильное совпадение по роли Lead PM в финтех, удаленка."
								},
								{
									"ads_id": "tg:101:2",
									"score": 70,
									"fit_reason": "Подходящий стек, но требуется частичный офис."
								},
								{
									"ads_id": "tg:101:3",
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

	if len(scoredJobs) != 2 { // score < 70 should be filtered out from digest candidates
		t.Fatalf("expected 2 scored matching jobs (score >= 70), got %d", len(scoredJobs))
	}

	if scoredJobs[0].Score != 90 {
		t.Errorf("expected score 90, got %d", scoredJobs[0].Score)
	}
	if scoredJobs[1].Score != 70 {
		t.Errorf("expected score 70, got %d", scoredJobs[1].Score)
	}
}

func TestClassifyJobs_ProviderFailover(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Server 1 -> 500 error
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer failServer.Close()

	// Server 2 -> success
	successServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{
							"evaluations": [
								{
									"ads_id": "tg:201:1",
									"score": 85,
									"fit_reason": "Хороший матч"
								}
							]
						}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer successServer.Close()

	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "failing",
		Endpoint: failServer.URL + "/v1",
		Model:    "m1",
		APIKey:   "k1",
		Priority: 1,
		IsActive: true,
	})
	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "working",
		Endpoint: successServer.URL + "/v1",
		Model:    "m2",
		APIKey:   "k2",
		Priority: 2,
		IsActive: true,
	})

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
		t.Fatalf("failover classify failed: %v", err)
	}

	if len(scored) != 1 || scored[0].Score != 85 {
		t.Errorf("expected 1 scored job with score 85, got %+v", scored)
	}
}

func TestClassifyJobs_CustomPromptNoPersist(t *testing.T) {
	ctx := context.Background()

	var capturedUserPrompt string
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		if messages, ok := reqBody["messages"].([]any); ok && len(messages) > 0 {
			if sys, ok := messages[0].(map[string]any); ok {
				capturedUserPrompt, _ = sys["content"].(string)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{
							"evaluations": [
								{
									"ads_id": "tg:301:1",
									"score": 92,
									"fit_reason": "Отличный матч под кастомный промпт"
								}
							]
						}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer mockServer.Close()

	st := setupClassifierTestStore(t, mockServer.URL)
	defer func() { _ = st.Close() }()

	_ = st.SaveJob(ctx, db.Job{
		AdsID: "tg:301:1",
		Title: "Specialized Role",
	})

	cls := rank.New(st)
	customPrompt := "Оценивай только специфический стек Go и AI"
	scored, err := cls.RankJobsWithPrompt(ctx, []db.Job{
		{
			AdsID: "tg:301:1",
			Title: "Specialized Role",
		},
	}, customPrompt, false)
	if err != nil {
		t.Fatalf("RankJobsWithPrompt failed: %v", err)
	}

	if len(scored) != 1 || scored[0].Score != 92 {
		t.Fatalf("expected 1 scored job, got %+v", scored)
	}

	if !strings.Contains(capturedUserPrompt, customPrompt) {
		t.Errorf("expected custom prompt %q in LLM system prompt, got: %s", customPrompt, capturedUserPrompt)
	}

	// Verify that the job was NOT persisted to DB rankings because persist=false
	dbJob, err := st.GetJobByAdsID(ctx, "tg:301:1")
	if err != nil {
		t.Fatalf("get job from DB: %v", err)
	}
	if dbJob != nil && dbJob.Score != nil {
		t.Errorf("expected job score to remain unpersisted (nil), got %v", *dbJob.Score)
	}
}
