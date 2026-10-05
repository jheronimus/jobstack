package filter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/fetch/headhunter"
	"jobstack/internal/filter"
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
			dropped, reason := filter.ShouldDrop(tc.text)
			if dropped != tc.shouldDrop {
				t.Errorf("text: %q -> got dropped=%v (reason=%s), want dropped=%v", tc.text, dropped, reason, tc.shouldDrop)
			}
		})
	}
}

func TestHeuristicExtraction_SalaryAndWorkMode(t *testing.T) {
	text1 := "Вакансия: Lead PM. Зарплата: от 250 000 до 350 000 руб. Формат: полная удаленка."
	salary1 := filter.ExtractSalaryHeuristic(text1)
	if !strings.Contains(salary1, "250 000") || !strings.Contains(salary1, "350 000") {
		t.Errorf("expected salary extracted, got %q", salary1)
	}
	mode1 := filter.ExtractWorkModeHeuristic(text1)
	if mode1 != "remote" {
		t.Errorf("expected mode 'remote', got %q", mode1)
	}

	text2 := "Ищем маркетолога в офис в Санкт-Петербурге. Оклад: 150000 - 200000 ₽"
	mode2 := filter.ExtractWorkModeHeuristic(text2)
	if mode2 != "office" {
		t.Errorf("expected mode 'office', got %q", mode2)
	}

	text3 := "Руководитель проекта. Гибридный график (2 дня офис, 3 дня дом)."
	mode3 := filter.ExtractWorkModeHeuristic(text3)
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

	// 2. Mock llmd server
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/decide" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"is_job": map[string]any{
						"answer":     true,
						"confidence": 0.95,
						"act_cost":   0.0,
						"escalated":  false,
					},
				},
				"duration_ms": 10,
			})
			return
		}
		if r.URL.Path == "/generate" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": `{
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
				"duration_ms": 150,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockServer.Close()

	// 3. Configure store with llmd_endpoint
	_ = st.SetSetting(ctx, "llmd_endpoint", mockServer.URL)

	// 4. Run Normalizer Pipeline Stage
	norm := filter.New(st)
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

	_ = st.SetSetting(ctx, "llmd_endpoint", failServer.URL)

	norm := filter.New(st)
	processed, saved, err := norm.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("unexpected fatal error: %v", err)
	}

	// Should not crash, ad remains pending if generation failed
	if saved != 0 {
		t.Errorf("expected 0 saved on daemon error, got %d", saved)
	}
	_ = processed
}

func TestInterceptTelegramAdWithHHLink(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	hhVacancyHTML := `
<!DOCTYPE html>
<html>
<head>
  <script type="application/ld+json">
  {
    "@context": "https://schema.org",
    "@type": "JobPosting",
    "title": "Senior Growth Product Manager",
    "description": "Drive user activation and retention.",
    "hiringOrganization": {
      "@type": "Organization",
      "name": "Acme Inc"
    },
    "jobLocation": {
      "@type": "Place",
      "address": {
        "@type": "PostalAddress",
        "addressLocality": "Remote"
      }
    },
    "baseSalary": {
      "@type": "MonetaryAmount",
      "currency": "USD",
      "value": {
        "@type": "QuantitativeValue",
        "minValue": 5000,
        "maxValue": 7000
      }
    },
    "datePosted": "2026-08-25T10:00:00Z"
  }
  </script>
</head>
</html>`

	hhServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vacancy/987654321" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(hhVacancyHTML))
			return
		}
		http.NotFound(w, r)
	}))
	defer hhServer.Close()

	// Ingest a raw Telegram ad containing an HH link (which would normally fail short text filter or cost LLM tokens)
	tgAdText := "Ищем сильного Growth PM: https://hh.ru/vacancy/987654321?utm_source=telegram&utm_campaign=boost"
	payloadMap := map[string]any{
		"text": tgAdText,
	}
	payloadBytes, _ := json.Marshal(payloadMap)

	now := time.Now().UTC()
	_, err = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:-100123456789:42",
			Fingerprint: "fp_tg_hh_intercept_1",
			Source:      "telegram",
			Category:    "product",
			Payload:     string(payloadBytes),
			PublishedAt: now,
		},
	})
	if err != nil {
		t.Fatalf("failed to save raw telegram ad: %v", err)
	}

	testFetcher := headhunter.NewFetcher(headhunter.Config{
		BaseURL: hhServer.URL,
	})
	engine := filter.NewWithFetcher(st, testFetcher)
	// We do not configure any LLM providers to strictly prove zero LLM tokens are needed!
	processed, saved, err := engine.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessPendingAds failed: %v", err)
	}

	if processed != 1 || saved != 1 {
		t.Fatalf("expected 1 processed & 1 saved job without LLM, got processed=%d, saved=%d", processed, saved)
	}

	// Verify job in store
	job, err := st.GetJobByAdsID(ctx, "hh:987654321")
	if err != nil || job == nil {
		t.Fatalf("expected job 'hh:987654321' in store, got: %v", err)
	}

	if job.Title != "Senior Growth Product Manager" {
		t.Errorf("expected Title 'Senior Growth Product Manager', got %q", job.Title)
	}
	if job.Employer != "Acme Inc" {
		t.Errorf("expected Employer 'Acme Inc', got %q", job.Employer)
	}
	if job.HHID != "987654321" {
		t.Errorf("expected HHID '987654321', got %q", job.HHID)
	}
	if job.TGID != "-100123456789:42" {
		t.Errorf("expected TGID '-100123456789:42', got %q", job.TGID)
	}
	if job.PrimaryURL() != "https://hh.ru/vacancy/987654321" {
		t.Errorf("expected PrimaryURL 'https://hh.ru/vacancy/987654321', got %q", job.PrimaryURL())
	}
	if job.SecondaryTGURL() != "https://t.me/c/123456789/42" {
		t.Errorf("expected SecondaryTGURL 'https://t.me/c/123456789/42', got %q", job.SecondaryTGURL())
	}

	// Verify original TG ad is marked processed
	pending, _ := st.GetPendingRawAds(ctx, 10)
	if len(pending) != 0 {
		t.Errorf("expected 0 pending ads, got %d", len(pending))
	}

	// Test Deduplication / Merging: another channel posts the same HH link
	tgAd2Text := "Duplicate vacancy: https://hh.ru/vacancy/987654321"
	payload2Map := map[string]any{"text": tgAd2Text}
	payload2Bytes, _ := json.Marshal(payload2Map)
	_, _ = st.SaveRawAds(ctx, []db.RawAd{
		{
			ID:          "tg:-100999999999:100",
			Fingerprint: "fp_tg_hh_intercept_2",
			Source:      "telegram",
			Category:    "product",
			Payload:     string(payload2Bytes),
			PublishedAt: now,
		},
	})

	proc2, saved2, err := engine.ProcessPendingAds(ctx, 10)
	if err != nil {
		t.Fatalf("second ProcessPendingAds failed: %v", err)
	}
	if proc2 != 1 || saved2 != 0 {
		t.Errorf("expected 1 processed & 0 newly saved on duplicate HH link, got proc=%d saved=%d", proc2, saved2)
	}
}

func TestExtractFallbackBody(t *testing.T) {
	raw := `#brand
Бренд-менеджер / Коммерческий представитель в ENERGON
Компания занимается продажей промышленных аккумуляторов.
Опыт работы от 2 лет в B2B продажах.
Откликнуться: https://finder.work/vacancies/12345
Бесплатный бот помощник @bot`

	body := filter.ExtractFallbackBody(raw)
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

