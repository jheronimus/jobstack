package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/cron"
	"jobstack/internal/db"
	"jobstack/internal/hh"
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
	_ = st.SetSetting(ctx, "schedule", "09:00")
	_ = st.SetSetting(ctx, "telegram_channels", `["chan1", "chan2"]`)
	_ = st.SetSetting(ctx, "hh_queries", "product manager\nмаркетолог")
	_ = st.SetSetting(ctx, "ai_look_for", "Product Manager")
	_ = st.SetSetting(ctx, "ai_avoid", "DevOps")
	_ = st.SetSetting(ctx, "ai_min_score", "70")

	// 2. Save sample raw ads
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
				"Поднять резюме сейчас",
			},
		},
		{
			tab: "settings",
			expected: []string{
				"Критерии поиска и ранжирования",
				"ai_system_prompt",
				"ai_look_for",
				"ai_avoid",
				"ai_min_score",
				"endpoint",
				"system1_model",
				"system2_model",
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

func TestTriggerEndpoints(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	sched := cron.New(st, cron.Config{})
	srv := server.New(st, server.Config{
		ConfigDir:  t.TempDir(),
		Dispatcher: sched.Dispatcher(),
	})

	endpoints := []struct {
		url     string
		badgeID string
	}{
		{"/api/fetch-telegram", "badge-fetch_telegram"},
		{"/api/fetch-hh", "badge-fetch_headhunter"},
		{"/api/filter", "badge-filter"},
		{"/api/rank", "badge-rank"},
		{"/api/trigger-digest", "badge-digest"},
		{"/api/hh/raise", "badge-hh_raise"},
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodPost, ep.url, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected HTTP 200 on POST %s, got %d", ep.url, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "status-banner") {
			t.Errorf("expected status-banner in response for %s, got %s", ep.url, body)
		}
		if !strings.Contains(body, ep.badgeID) || !strings.Contains(body, "hx-swap-oob=\"outerHTML\"") {
			t.Errorf("expected OOB badge swap for %s in response, got %s", ep.badgeID, body)
		}
	}
}

type mockRunningDispatcher struct {
	runningTask string
}

func (m *mockRunningDispatcher) Trigger(taskName string) error {
	return nil
}

func (m *mockRunningDispatcher) Run(ctx context.Context, taskName string) error {
	return nil
}

func (m *mockRunningDispatcher) RunHHRaise(ctx context.Context) (*hh.RaiseResult, error) {
	return nil, nil
}

func (m *mockRunningDispatcher) IsRunning(taskName string) bool {
	return taskName == m.runningTask
}

func TestTaskBadgeEndpoint(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	mockDisp := &mockRunningDispatcher{runningTask: "filter"}
	srv := server.New(st, server.Config{
		ConfigDir:  t.TempDir(),
		Dispatcher: mockDisp,
	})

	// 1. Running task -> returns checking spinner + hx-trigger
	req1 := httptest.NewRequest(http.MethodGet, "/api/tasks/filter/badge", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec1.Code)
	}
	body1 := rec1.Body.String()
	if !strings.Contains(body1, "status-badge checking") || !strings.Contains(body1, "hx-trigger=\"every 1s\"") {
		t.Errorf("expected checking badge with polling trigger, got: %s", body1)
	}

	// 2. Idle/completed task -> returns status without hx-trigger
	req2 := httptest.NewRequest(http.MethodGet, "/api/tasks/fetch_telegram/badge", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec2.Code)
	}
	body2 := rec2.Body.String()
	if strings.Contains(body2, "hx-trigger") {
		t.Errorf("idle task badge should not contain hx-trigger, got: %s", body2)
	}
	if !strings.Contains(body2, "badge-fetch_telegram") {
		t.Errorf("expected badge-fetch_telegram in badge, got: %s", body2)
	}

	// 3. Invalid task -> 404
	req3 := httptest.NewRequest(http.MethodGet, "/api/tasks/non_existent/badge", nil)
	rec3 := httptest.NewRecorder()
	srv.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusNotFound {
		t.Errorf("expected HTTP 404 for unknown task, got %d", rec3.Code)
	}
}

func TestDashboard_RunningTaskBadge(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	mockDisp := &mockRunningDispatcher{runningTask: "rank"}
	srv := server.New(st, server.Config{
		ConfigDir:  t.TempDir(),
		Dispatcher: mockDisp,
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<span id="badge-rank" class="status-badge checking"`) {
		t.Errorf("expected running badge for rank on dashboard, got: %s", body)
	}
}

func TestDashboard_RelativeAPIEndpoints(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `hx-get="/api`) || strings.Contains(body, `hx-post="/api`) {
		t.Errorf("rendered HTML should not contain absolute /api endpoints (breaks subpath proxying)")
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

func TestRenderDashboard_DigestPendingDelivery(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	digestText := "<b><a href=\"https://hh.ru/1\">Job 1</a></b>\n<b><a href=\"https://hh.ru/2\">Job 2</a></b>"
	_, err = st.SaveDigest(ctx, digestText, "pending_delivery")
	if err != nil {
		t.Fatalf("failed to save digest: %v", err)
	}

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "status-badge warn") {
		t.Errorf("expected warning status-badge for pending digest, got body:\n%s", body)
	}
	if !strings.Contains(body, "ожидает отправки (2 вакансий)") {
		t.Errorf("expected 'ожидает отправки (2 вакансий)' in dashboard, got body:\n%s", body)
	}
}




