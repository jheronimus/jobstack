package clean_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/clean"
	"jobstack/internal/db"
)

func TestDeterministicFilter_DropSpamAndResumes(t *testing.T) {
	testCases := []struct {
		name       string
		text       string
		shouldDrop bool
		dropReason string
	}{
		{
			name:       "Real vacancy",
			text:       "Ищем Senior Product Manager в финтех стартап. Опыт от 3 лет. Зарплата от 300 000 руб. Откликаться в лс @hr_lead",
			shouldDrop: false,
		},
		{
			name:       "Candidate resume hashtag",
			text:       "#резюме Привет! Я Product Manager с опытом 4 года в e-commerce, ищу работу на удаленке. Мой стек: SQL, Amplitude.",
			shouldDrop: true,
			dropReason: "resume",
		},
		{
			name:       "Looking for work phrase",
			text:       "Привет всем! Я открыт к предложениям на позицию маркетолога или бренд-менеджера. Мое портфолио по ссылке...",
			shouldDrop: true,
			dropReason: "resume",
		},
		{
			name:       "Webinar event announcement",
			text:       "Приглашаем на бесплатный вебинар: как войти в продакт-менеджмент в 2026 году. Регистрация по ссылке...",
			shouldDrop: true,
			dropReason: "event",
		},
		{
			name:       "Event announcement with date and time",
			text:       "Code Retreat с видом на Финский: 1 августа, 11:30, Санкт-Петербург. День TDD и парных сессий.",
			shouldDrop: true,
			dropReason: "event",
		},
		{
			name:       "Conference with date, year and time",
			text:       "Приглашаем на конференцию для технических специалистов. Когда: 23 апреля 2026, 15:00, Москва и онлайн-трансляция.",
			shouldDrop: true,
			dropReason: "event",
		},
		{
			name:       "Vacancy with work hours only",
			text:       "Ищем менеджера по продажам в офис. График работы 9:00–18:00, пять дней в неделю. Оклад 120 000 руб.",
			shouldDrop: false,
		},
		{
			name:       "Vacancy with schedule notation",
			text:       "Ищем аналитика данных, удалённо. График 5/2, готовность к дежурствам 24/7 не требуется. Зарплата от 200 000 руб.",
			shouldDrop: false,
		},
		{
			name:       "Vacancy with date but no time",
			text:       "Запускаем Fast Track для senior DS: собеседования начнутся 12 августа, офферы в течение недели.",
			shouldDrop: false,
		},
		{
			name:       "Date and time on different lines",
			text:       "Старт программы стажировок.\n23 июля\nСобеседования проходят ежедневно в 17:00 по мск.",
			shouldDrop: false,
		},
		{
			name:       "Crypto spam",
			text:       "Новый airdrop токенов от крипто-проекта! Успейте забрать бесплатные монеты в казино...",
			shouldDrop: true,
			dropReason: "spam",
		},
		{
			name:       "Too short text",
			text:       "Подписывайтесь на канал!",
			shouldDrop: true,
			dropReason: "short",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dropped, reason := clean.ShouldDrop(tc.text)
			if dropped != tc.shouldDrop {
				t.Errorf("text: %q -> got dropped=%v (reason=%s), want dropped=%v", tc.text, dropped, reason, tc.shouldDrop)
			}
		})
	}
}

func TestHeuristicExtraction_SalaryAndWorkMode(t *testing.T) {
	text1 := "Вакансия: Lead PM. Зарплата: от 250 000 до 350 000 руб. Формат: полная удаленка."
	salary1 := clean.ExtractSalaryHeuristic(text1)
	if !strings.Contains(salary1, "250 000") || !strings.Contains(salary1, "350 000") {
		t.Errorf("expected salary extracted, got %q", salary1)
	}
	mode1 := clean.ExtractWorkModeHeuristic(text1)
	if mode1 != "remote" {
		t.Errorf("expected mode 'remote', got %q", mode1)
	}

	text2 := "Ищем маркетолога в офис в Санкт-Петербурге. Оклад: 150000 - 200000 ₽"
	mode2 := clean.ExtractWorkModeHeuristic(text2)
	if mode2 != "office" {
		t.Errorf("expected mode 'office', got %q", mode2)
	}

	text3 := "Руководитель проекта. Гибридный график (2 дня офис, 3 дня дом)."
	mode3 := clean.ExtractWorkModeHeuristic(text3)
	if mode3 != "hybrid" {
		t.Errorf("expected mode 'hybrid', got %q", mode3)
	}
}

func TestNormalizer_BatchProcessingWithMockLLM(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 1. Setup mock raw ads
	rawAds := []db.RawAd{
		{
			ID:          "tg:100:1",
			Fingerprint: "fp_pm_1",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Ищем Senior Product Manager в финтех. Опыт от 3 лет. Зарплата от 300 000 руб.","channel_username":"tg_jobs","message_id":1}`,
			PublishedAt: time.Now().UTC(),
		},
		{
			ID:          "tg:100:2",
			Fingerprint: "fp_resume_2",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"#резюме Ищу работу продактом","channel_username":"tg_jobs","message_id":2}`,
			PublishedAt: time.Now().UTC(),
		},
	}
	if _, err := st.SaveRawAds(ctx, rawAds); err != nil {
		t.Fatalf("save raw ads: %v", err)
	}

	// 2. Mock LLM server
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/systemone" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"is_job": map[string]any{
						"type":        "noul",
						"probability": 0.95,
					},
				},
			})
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": `{
								"title": "Senior Product Manager",
								"company": "Fintech Corp",
								"salary_from": 300000,
								"salary_to": 400000,
								"currency": "RUB",
								"work_mode": "remote",
								"summary": "- Drive product roadmap\n- Lead cross-functional team",
								"score": 85,
								"fit_reason": "Matches target role"
							}`,
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockServer.Close()

	// 3. Configure store with endpoint
	_ = st.SetSetting(ctx, "endpoint", mockServer.URL)

	// 4. Run Normalizer Pipeline Stage
	norm := clean.New(st)
	processedCount, normalizedJobsCount, err := norm.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessPendingAds failed: %v", err)
	}

	if processedCount != 2 {
		t.Errorf("expected 2 ads processed (1 normalized + 1 filtered), got %d", processedCount)
	}
	if normalizedJobsCount != 1 {
		t.Errorf("expected 1 normalized job created, got %d", normalizedJobsCount)
	}

	// Verify job saved in database
	job, err := st.GetJobByAdsID(ctx, "tg:100:1")
	if err != nil {
		t.Fatalf("failed to get job tg:100:1: %v", err)
	}
	if job == nil {
		t.Fatal("expected non-nil job for tg:100:1")
	}
	if job.Title != "Senior Product Manager" {
		t.Errorf("expected Title 'Senior Product Manager', got %q", job.Title)
	}
	if job.Employer != "Fintech Corp" {
		t.Errorf("expected Employer 'Fintech Corp', got %q", job.Employer)
	}

	// Verify pending queue is now 0
	pending, err := st.GetPendingRawAds(ctx, 10)
	if err != nil {
		t.Fatalf("get pending ads: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("expected 0 pending ads, got %d", len(pending))
	}
}

func TestNormalizer_DaemonErrorHandling(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Raw ad
	_, _ = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:200:1",
			Fingerprint: "fp_failover_1",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"Ищем Head of Marketing. Опыт 5 лет. Зарплата 400 000 руб."}`,
			PublishedAt: time.Now().UTC(),
		},
	})

	// Server returning 500 error
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Daemon internal error", http.StatusInternalServerError)
	}))
	defer failServer.Close()

	_ = st.SetSetting(ctx, "endpoint", failServer.URL)

	norm := clean.New(st)
	_, saved, err := norm.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("unexpected fatal error: %v", err)
	}

	// Should not crash, ad remains pending if generation failed
	if saved != 0 {
		t.Errorf("expected 0 saved on daemon error, got %d", saved)
	}
}

func TestExtractFallbackBody(t *testing.T) {
	raw := `#brand
Бренд-менеджер / Коммерческий представитель в ENERGON
Компания занимается продажей промышленных аккумуляторов.
Опыт работы от 2 лет в B2B продажах.
Откликнуться: https://finder.work/vacancies/12345
Бесплатный бот помощник @bot`

	body := clean.ExtractFallbackBody(raw)
	if body == "" {
		t.Fatal("expected non-empty fallback body")
	}
	if strings.Contains(body, "#brand") {
		t.Errorf("expected hashtags stripped, got %q", body)
	}
	if strings.Contains(body, "finder.work") {
		t.Errorf("expected link stripped, got %q", body)
	}
	if !strings.Contains(body, "Бренд-менеджер") {
		t.Errorf("expected job title in fallback body, got %q", body)
	}
}

func TestDigestDetectionHelpers(t *testing.T) {
	digestText := "Подборка вакансий:\n1. PMM: https://site.com/1\n2. SMM: https://site.com/2\n3. Dev: https://site.com/3"
	if !clean.IsMultiVacancyDigest(digestText) {
		t.Error("expected IsMultiVacancyDigest to be true")
	}

	extURLs := clean.FindExternalURLs(digestText + "\nканал https://t.me/mychannel")
	if len(extURLs) != 3 {
		t.Errorf("expected 3 external URLs without t.me, got %d", len(extURLs))
	}

	bareText := "Вакансия: https://notion.site/job123"
	if !clean.IsBareLinkPost(bareText) {
		t.Error("expected IsBareLinkPost to be true for short text with URL")
	}

	first := clean.FirstExternalURL("Инфо тут https://t.me/ch и вот ссылка https://notion.site/job123")
	if first != "https://notion.site/job123" {
		t.Errorf("expected first external URL to be notion.site, got %q", first)
	}
}

func TestClean_DigestSplitting(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_, err = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:500:10",
			Fingerprint: "fp_digest_10",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"Подборка вакансий:\n1. Lead PMM: https://company.com/pmm\n2. Content Lead: https://company.com/content"}`,
			PublishedAt: time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("failed to save raw ad: %v", err)
	}

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/chat/completions" {
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			messages, _ := req["messages"].([]any)
			userMsg := ""
			for _, m := range messages {
				mm, _ := m.(map[string]any)
				if mm["role"] == "user" {
					userMsg, _ = mm["content"].(string)
				}
			}

			if strings.Contains(userMsg, "Раздели этот дайджест") {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{
						{
							"message": map[string]any{
								"content": `{
									"vacancies": [
										{"title": "Lead PMM", "text": "Lead PMM at Acme", "url": "https://company.com/pmm"},
										{"title": "Content Lead", "text": "Content Lead at Acme", "url": "https://company.com/content"}
									]
								}`,
							},
						},
					},
				})
				return
			}

			// Normalization prompt
			title := "Lead PMM"
			if strings.Contains(userMsg, "Content Lead") {
				title = "Content Lead"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": fmt.Sprintf(`{
								"title": %q,
								"company": "Acme",
								"work_mode": "remote",
								"summary": "- Manage projects"
							}`, title),
						},
					},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockServer.Close()

	_ = st.SetSetting(ctx, "endpoint", mockServer.URL)

	engine := clean.New(st)
	processed, saved, err := engine.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessPendingAds failed: %v", err)
	}

	if processed != 1 {
		t.Errorf("expected 1 raw ad processed, got %d", processed)
	}
	if saved != 2 {
		t.Errorf("expected 2 jobs saved from digest split, got %d", saved)
	}

	job1, err := st.GetJobByAdsID(ctx, "tg:500:10#1")
	if err != nil || job1 == nil {
		t.Fatalf("expected job tg:500:10#1 to exist: %v", err)
	}
	if job1.Title != "Lead PMM" {
		t.Errorf("expected title 'Lead PMM', got %q", job1.Title)
	}
	if job1.PrimaryURL() != "https://t.me/c/500/10" {
		t.Errorf("expected PrimaryURL to strip subindex and link to TG, got %q", job1.PrimaryURL())
	}
	if job1.ExtraURLs != "https://company.com/pmm" {
		t.Errorf("expected ExtraURLs 'https://company.com/pmm', got %q", job1.ExtraURLs)
	}

	job2, err := st.GetJobByAdsID(ctx, "tg:500:10#2")
	if err != nil || job2 == nil {
		t.Fatalf("expected job tg:500:10#2 to exist: %v", err)
	}
	if job2.Title != "Content Lead" {
		t.Errorf("expected title 'Content Lead', got %q", job2.Title)
	}
	if job2.PrimaryURL() != "https://t.me/c/500/10" {
		t.Errorf("expected PrimaryURL to strip subindex and link to TG, got %q", job2.PrimaryURL())
	}
	if job2.ExtraURLs != "https://company.com/content" {
		t.Errorf("expected ExtraURLs 'https://company.com/content', got %q", job2.ExtraURLs)
	}
}

func TestClean_ShortItemWebEnrichment(t *testing.T) {
	webServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		html := `
		<!DOCTYPE html>
		<html>
		<body>
			<h1>Head of Growth</h1>
			<p>We are searching for a Head of Growth with extensive B2B SaaS background and SQL skills.</p>
		</body>
		</html>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	defer webServer.Close()

	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_, err = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:600:20",
			Fingerprint: "fp_short_20",
			Source:      "telegram",
			Category:    "growth",
			Payload:     fmt.Sprintf(`{"text":"Ищем Head of Growth: %s"}`, webServer.URL),
			PublishedAt: time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("save raw ad: %v", err)
	}

	var receivedPrompt string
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
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			messages, _ := req["messages"].([]any)
			for _, m := range messages {
				mm, _ := m.(map[string]any)
				if mm["role"] == "user" {
					receivedPrompt, _ = mm["content"].(string)
				}
			}

			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": `{
								"title": "Head of Growth",
								"company": "SaaS Co",
								"work_mode": "remote",
								"summary": "- Scale user acquisition"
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

	_ = st.SetSetting(ctx, "endpoint", mockLLM.URL)

	engine := clean.New(st)
	_, saved, err := engine.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessPendingAds failed: %v", err)
	}

	if saved != 1 {
		t.Fatalf("expected 1 job saved, got %d", saved)
	}

	// Verify that webServer content was fetched and injected into prompt
	if !strings.Contains(receivedPrompt, "extensive B2B SaaS background") {
		t.Errorf("expected scraped web content in LLM prompt, got: %s", receivedPrompt)
	}

	job, err := st.GetJobByAdsID(ctx, "tg:600:20")
	if err != nil || job == nil {
		t.Fatalf("expected job tg:600:20: %v", err)
	}
	if job.ExtraURLs != webServer.URL {
		t.Errorf("expected ExtraURLs %q, got %q", webServer.URL, job.ExtraURLs)
	}
}


