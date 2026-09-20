package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/server"
)

func setupTestStore(t *testing.T) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}

	// 1. Configure settings
	_ = st.SetSetting(ctx, "filter_prompt", "Extract job fields into JSON")
	_ = st.SetSetting(ctx, "rank_prompt", "Score job relevance 1-100")
	_ = st.SetSetting(ctx, "schedule", "09:00")
	_ = st.SetSetting(ctx, "telegram_channels", `["chan1", "chan2"]`)
	_ = st.SetSetting(ctx, "hh_queries", "product manager\nмаркетолог")

	// 2. Configure active provider
	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "OpenCode Go",
		Endpoint: "https://opencode.ai/zen/go/v1",
		Model:    "ox-alpha-free",
		APIKey:   "sk-test",
		Priority: 1,
		IsActive: true,
	})

	// 3. Save sample raw ads
	rawAds := []db.RawAd{
		{
			ID:          "tg:1001:1",
			Fingerprint: "fp1",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"Marketing Lead"}`,
			PublishedAt: time.Now().UTC(),
		},
		{
			ID:          "hh:2002",
			Fingerprint: "fp2",
			Source:      "headhunter",
			Category:    "product",
			Payload:     `{"name":"Senior PM"}`,
			PublishedAt: time.Now().UTC(),
		},
	}
	if _, err := st.SaveRawAds(ctx, rawAds); err != nil {
		t.Fatalf("failed to save raw ads: %v", err)
	}

	// 4. Save normalized jobs
	jobs := []db.Job{
		{
			AdsID:    "tg:1001:1",
			Title:    "Head of Product",
			Employer: "Acme Corp",
			Location: "Remote",
			WorkMode: "remote",
			Salary:   "350 000 ₽",
			Body:     "- Lead product strategy\n- Manage team of 5",
		},
		{
			AdsID:    "hh:2002",
			Title:    "Product Marketing Lead",
			Employer: "Tech Solutions",
			Location: "Moscow",
			WorkMode: "hybrid",
			Salary:   "250 000 ₽",
			Body:     "- Growth loops\n- GTM strategy",
		},
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("failed to save jobs: %v", err)
	}

	// 5. Save rankings
	now := time.Now().UTC()
	_ = st.SaveJobRankings(ctx, []db.JobRanking{
		{
			AdsID:     "tg:1001:1",
			Score:     92,
			FitReason: "Great leadership match in product",
			RankedAt:  now,
		},
		{
			AdsID:     "hh:2002",
			Score:     78,
			FitReason: "Solid marketing alignment",
			RankedAt:  now,
		},
	})

	// 6. Save a sample digest
	_, _ = st.SaveDigest(ctx, "Sample Daily Digest Content", "delivered")

	return st
}

func TestRenderTabbedDashboard(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	contentType := rec.Header().Get("Content-Type")
	if !strings.Contains(contentType, "text/html") {
		t.Errorf("expected Content-Type text/html, got %q", contentType)
	}

	body := rec.Body.String()

	// Verify header, tabs, and dashboard content
	expectedFragments := []string{
		"Jobstack",
		"Сегодня",
		"?tab=dashboard",
		"?tab=digest",
		"?tab=telegram",
		"?tab=headhunter",
		"?tab=settings",
		"Статус",
		"Дайджест",
		"Настройки AI",
		"LLM",
		"Telegram",
		"HeadHunter",
		"Расписание",
		"Интервал",
		"Последний статус",
		"Сбор из Telegram",
		"Сбор из Headhunter",
		"Фильтр",
		"Ранжирование",
		"Сбор и отправка дайджеста",
		"Авто-поднятие резюме на HH",
		"Симуляция активности на HH",
	}

	for _, fragment := range expectedFragments {
		if !strings.Contains(body, fragment) {
			t.Errorf("expected HTML body to contain %q, but it was missing", fragment)
		}
	}
}

func TestRenderDigestTab(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=digest", nil)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /?tab=digest, got %d", rec.Code)
	}

	body := rec.Body.String()

	// Verify digest content and rendered vacancy cards
	expectedFragments := []string{
		"Последний сформированный дайджест",
		"Head of Product",
		"Acme Corp",
		"350 000 ₽",
		"Great leadership match in product",
		"Product Marketing Lead",
		"Tech Solutions",
		"Показать исходный Telegram HTML текст",
	}

	for _, fragment := range expectedFragments {
		if !strings.Contains(body, fragment) {
			t.Errorf("expected HTML body to contain %q, but it was missing", fragment)
		}
	}
}

func TestRenderDigestTab_NoMatchingJobs(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	_, _ = st.SaveDigest(ctx, "Нет подходящих вакансий (с оценкой 70%+).", "delivered")

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=digest", nil)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /?tab=digest, got %d", rec.Code)
	}

	body := rec.Body.String()

	if !strings.Contains(body, "Всего отобрано вакансий: <strong>0</strong>") {
		t.Errorf("expected count 0 in digest summary, body: %s", body)
	}
	if !strings.Contains(body, "В дайджесте нет подходящих вакансий") {
		t.Errorf("expected empty state message in digest tab, body: %s", body)
	}
	if strings.Contains(body, "Head of Product") {
		t.Errorf("expected no job cards rendered when digest has 0 jobs")
	}
}

func TestRenderSettingsTabs(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	tabs := []struct {
		tab      string
		expected []string
	}{
		{
			tab: "telegram",
			expected: []string{
				"Авторизация клиента (MTProto)",
				"Источники Telegram",
				"Настройки Telegram-бота",
				"telegram_token",
				"telegram_chat_id",
			},
		},
		{
			tab: "headhunter",
			expected: []string{
				"Настройки HeadHunter",
				"hh_cookies",
				"hh_queries",
				"hh_raise_enabled",
				"hh_refresh_enabled",
				"Поднять резюме сейчас",
			},
		},
		{
			tab: "settings",
			expected: []string{
				"Промпты AI",
				"Фильтры",
				"filter_prompt",
				"Ранжирование",
				"rank_prompt",
				"Настройки модели",
				"OpenCode Go",
				"ox-alpha-free",
			},
		},
	}

	for _, tc := range tabs {
		req := httptest.NewRequest(http.MethodGet, "/?tab="+tc.tab, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected HTTP 200 on /?tab=%s, got %d", tc.tab, rec.Code)
		}

		body := rec.Body.String()
		for _, fragment := range tc.expected {
			if !strings.Contains(body, fragment) {
				t.Errorf("tab %q missing expected fragment %q", tc.tab, fragment)
			}
		}
	}
}

func TestPromptInlineEditor(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// 1. GET inline form
	req := httptest.NewRequest(http.MethodGet, "/settings/prompt?key=filter_prompt", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on GET /settings/prompt, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Extract job fields into JSON") {
		t.Errorf("expected prompt text in form, got: %s", rec.Body.String())
	}

	// 2. POST update
	form := url.Values{}
	form.Set("key", "filter_prompt")
	form.Set("value", "Updated prompt text for testing")

	postReq := httptest.NewRequest(http.MethodPost, "/settings/prompt", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()

	srv.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on POST /settings/prompt, got %d", postRec.Code)
	}

	// Verify database setting was updated
	updatedVal, err := st.GetSetting(context.Background(), "filter_prompt")
	if err != nil {
		t.Fatalf("failed to get setting: %v", err)
	}
	if updatedVal != "Updated prompt text for testing" {
		t.Errorf("expected updated setting value, got %q", updatedVal)
	}
}

func TestProviderSave(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	form := url.Values{}
	form.Set("name", "Custom AI")
	form.Set("endpoint", "https://api.custom.com/v1")
	form.Set("model", "custom-model")
	form.Set("api_key", "sk-custom")

	postReq := httptest.NewRequest(http.MethodPost, "/api/providers/save", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()

	srv.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on POST /api/providers/save, got %d", postRec.Code)
	}

	if !strings.Contains(postRec.Body.String(), "Custom AI") {
		t.Errorf("expected success banner with provider name, got: %s", postRec.Body.String())
	}

	dashReq := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	dashRec := httptest.NewRecorder()
	srv.ServeHTTP(dashRec, dashReq)
	if !strings.Contains(dashRec.Body.String(), "Custom AI") {
		t.Errorf("expected dashboard tab to show newly saved provider 'Custom AI', got: %s", dashRec.Body.String())
	}
}

func TestTriggerEndpoints(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	endpoints := []string{
		"/api/fetch-telegram",
		"/api/fetch-hh",
		"/api/filter",
		"/api/rank",
		"/api/trigger-digest",
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodPost, ep, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected HTTP 200 on POST %s, got %d", ep, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "status-banner") {
			t.Errorf("expected status-banner in response for %s, got %s", ep, rec.Body.String())
		}
	}
}

func TestHealthAndStatusEndpoints(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// GET /healthz
	req1 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"status":"ok"`) {
		t.Errorf("unexpected /healthz response: %s", rec1.Body.String())
	}

	// GET /status
	req2 := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"pending_ads":2`) {
		t.Errorf("unexpected /status response: %s", rec2.Body.String())
	}
}

func TestSubpathRouting(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// 1. /jobstack -> redirect to /jobstack/
	reqRedirect := httptest.NewRequest(http.MethodGet, "/jobstack", nil)
	recRedirect := httptest.NewRecorder()
	srv.ServeHTTP(recRedirect, reqRedirect)
	if recRedirect.Code != http.StatusPermanentRedirect {
		t.Fatalf("expected redirect 308, got %d", recRedirect.Code)
	}
	if loc := recRedirect.Header().Get("Location"); loc != "/jobstack/" {
		t.Errorf("expected Location /jobstack/, got %s", loc)
	}

	// 2. /jobstack/ -> 200 OK dashboard
	reqDash := httptest.NewRequest(http.MethodGet, "/jobstack/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /jobstack/, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "Jobstack") {
		t.Errorf("expected dashboard html on /jobstack/")
	}

	// 3. /jobstack/static/style.css -> 200 OK
	reqStatic := httptest.NewRequest(http.MethodGet, "/jobstack/static/style.css", nil)
	recStatic := httptest.NewRecorder()
	srv.ServeHTTP(recStatic, reqStatic)
	if recStatic.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /jobstack/static/style.css, got %d", recStatic.Code)
	}

	// 4. /jobstack/status -> 200 OK status json
	reqStatus := httptest.NewRequest(http.MethodGet, "/jobstack/status", nil)
	recStatus := httptest.NewRecorder()
	srv.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"pending_ads":2`) {
		t.Fatalf("expected valid status on /jobstack/status, got %d %s", recStatus.Code, recStatus.Body.String())
	}
}

func TestTelegramBrowser_Unauthorized(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(), // empty dir -> not authorized
	})

	req := httptest.NewRequest(http.MethodGet, "/api/telegram/browser", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "Сессия Telegram не активна") {
		t.Errorf("expected unauthorized session notice in browser response, got %s", body)
	}
}

func TestTelegramExport_Unauthorized(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(), // empty dir -> not authorized
	})

	req := httptest.NewRequest(http.MethodGet, "/api/telegram/channels/export", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401, got %d", rec.Code)
	}
}

func TestHeadHunterAuthStatus_NoCookies(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/hh/auth/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Без куки") {
		t.Errorf("expected 'Без куки' in auth status, got %s", body)
	}
}

func TestHeadHunterAuthStatus_InvalidCookies(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(context.Background(), "hh_cookies", "hhtoken=invalid-token")

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/hh/auth/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Ошибка авторизации") && !strings.Contains(body, "error") {
		t.Errorf("expected 'Ошибка авторизации' for invalid cookies, got %s", body)
	}
}

func TestHeadHunterDashboard_StatusBadges(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// 1. Without cookies -> warn badge
	req1 := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if !strings.Contains(rec1.Body.String(), "Без куки") {
		t.Errorf("expected dashboard to show 'Без куки' without cookies")
	}

	// 2. With invalid cookies -> error badge ("Требует вход")
	_ = st.SetSetting(context.Background(), "hh_cookies", "hhtoken=expired")
	req2 := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if !strings.Contains(rec2.Body.String(), "Требует вход") {
		t.Errorf("expected dashboard to show 'Требует вход' with invalid cookies, got %s", rec2.Body.String())
	}
}

func TestAIStatus_Endpoint(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/ai/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	// OpenCode Go with ox-alpha-free (non-existent model) should report error badge
	if !strings.Contains(body, "status-badge") {
		t.Errorf("expected status-badge in /api/ai/status response, got %s", body)
	}
}

func TestAIDashboard_StatusBadges(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on dashboard, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "LLM") {
		t.Errorf("expected dashboard to contain LLM card")
	}
}

func TestCompanySites_WebUI(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// 1. Check Dashboard has «Сайты компаний» card & schedule entry
	reqDash := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on dashboard, got %d", recDash.Code)
	}
	dashBody := recDash.Body.String()
	if !strings.Contains(dashBody, "Сайты компаний") {
		t.Errorf("expected dashboard to contain 'Сайты компаний' tab/card, got: %s", dashBody)
	}
	if !strings.Contains(dashBody, "Сбор с сайтов компаний") {
		t.Errorf("expected dashboard to contain 'Сбор с сайтов компаний' schedule task")
	}

	// 2. Check «Сайты компаний» tab renders
	reqWeb := httptest.NewRequest(http.MethodGet, "/?tab=web", nil)
	recWeb := httptest.NewRecorder()
	srv.ServeHTTP(recWeb, reqWeb)
	if recWeb.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on web tab, got %d", recWeb.Code)
	}
	webBody := recWeb.Body.String()
	if !strings.Contains(webBody, "Яндекс") {
		t.Errorf("expected seeded company 'Яндекс' in web tab, got: %s", webBody)
	}
}

func TestCompanySites_APIs(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	// 1. Toggle site state
	formData := url.Values{
		"id":      {"yandex"},
		"enabled": {"0"},
	}
	reqToggle := httptest.NewRequest(http.MethodPost, "/api/company-sites/toggle", strings.NewReader(formData.Encode()))
	reqToggle.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recToggle := httptest.NewRecorder()
	srv.ServeHTTP(recToggle, reqToggle)

	if recToggle.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on toggle, got %d", recToggle.Code)
	}
	if !strings.Contains(recToggle.Body.String(), "отключен") {
		t.Errorf("expected site to be disabled, got %s", recToggle.Body.String())
	}

	// Check DB state
	site, err := st.GetCompanySite(context.Background(), "yandex")
	if err != nil || site.IsEnabled {
		t.Errorf("expected site yandex to be disabled in DB, got %+v, err=%v", site, err)
	}

	// 2. Add new site
	addForm := url.Values{
		"name": {"Тестовая Компания"},
		"url":  {"https://career.example.com/jobs"},
	}
	reqAdd := httptest.NewRequest(http.MethodPost, "/api/company-sites/add", strings.NewReader(addForm.Encode()))
	reqAdd.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recAdd := httptest.NewRecorder()
	srv.ServeHTTP(recAdd, reqAdd)

	if recAdd.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on add site, got %d", recAdd.Code)
	}
	if !strings.Contains(recAdd.Body.String(), "Тестовая Компания") {
		t.Errorf("expected success banner with company name, got %s", recAdd.Body.String())
	}

	// 3. Trigger manual fetch
	reqFetch := httptest.NewRequest(http.MethodPost, "/api/fetch-web", nil)
	recFetch := httptest.NewRecorder()
	srv.ServeHTTP(recFetch, reqFetch)
	if recFetch.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on fetch-web, got %d", recFetch.Code)
	}
	if !strings.Contains(recFetch.Body.String(), "запущен в фоне") {
		t.Errorf("expected fetch web success banner, got %s", recFetch.Body.String())
	}
}





