package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func setupServerTestStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}

	_ = st.SetSetting(ctx, "schedule", "09:00")
	_ = st.SetSetting(ctx, "telegram_channels", `["chan1", "chan2"]`)
	_ = st.SetSetting(ctx, "hh_queries", "product manager\nмаркетолог")
	_ = st.SetSetting(ctx, "ai_look_for", "Product Manager")

	rawAds := []RawAd{
		{
			ID:          "tg:1001:1",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"Marketing Lead"}`,
			PublishedAt: time.Now().UTC(),
		},
		{
			ID:          "hh:2002",
			Source:      "headhunter",
			Category:    "product",
			Payload:     `{"name":"Senior PM"}`,
			PublishedAt: time.Now().UTC(),
		},
	}
	if _, err := st.SaveRawAds(ctx, rawAds); err != nil {
		t.Fatalf("failed to save raw ads: %v", err)
	}

	now := time.Now().UTC()
	jobs := []Job{
		{
			AdsID:        "tg:1001:1",
			Title:        "Head of Product",
			Employer:     "Acme Corp",
			Location:     "Remote",
			WorkMode:     "remote",
			Country:      "Russia",
			Town:         "Moscow",
			Salary:       "350 000 ₽",
			Body:         "- Lead product strategy\n- Manage team of 5",
			FitReason:    "Great leadership match in product",
			IsTargetRole: true,
			IsEligible:   true,
			EvaluatedAt:  &now,
		},
		{
			AdsID:        "hh:2002",
			Title:        "Product Marketing Lead",
			Employer:     "Tech Solutions",
			Location:     "Moscow",
			WorkMode:     "hybrid",
			Country:      "Russia",
			Town:         "Moscow",
			Salary:       "250 000 ₽",
			Body:         "- Growth loops\n- GTM strategy",
			FitReason:    "Solid marketing alignment",
			IsTargetRole: true,
			IsEligible:   true,
			EvaluatedAt:  &now,
		},
	}
	for _, j := range jobs {
		if err := st.SaveJob(ctx, j); err != nil {
			t.Fatalf("failed to save job: %v", err)
		}
	}

	_, _ = st.SaveDigest(ctx, "Sample Daily Digest Content", "delivered")
	return st
}

func TestRenderTabbedDashboard(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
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
		"Telegram (сбор и скоринг)",
		"HeadHunter (сбор и скоринг)",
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
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=digest", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /?tab=digest, got %d", rec.Code)
	}

	body := rec.Body.String()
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
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	tabs := []struct {
		tab      string
		expected []string
	}{
		{
			tab: "telegram",
			expected: []string{
				"telegram_token",
				"telegram_chat_id",
				"tg_api_id",
				"tg_api_hash",
			},
		},
		{
			tab: "headhunter",
			expected: []string{
				"hh_cookies",
				"hh_queries",
				"hh_raise_enabled",
			},
		},
		{
			tab: "settings",
			expected: []string{
				"Критерии поиска и оценки",
				"ai_look_for",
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
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	sched := NewScheduler(st, CronConfig{})
	srv := NewServer(st, ServerConfig{
		ConfigDir:  t.TempDir(),
		Dispatcher: sched.Dispatcher(),
	})

	endpoints := []struct {
		url     string
		badgeID string
	}{
		{"/api/tg", "badge-tg"},
		{"/api/hh", "badge-hh"},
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

func (m *mockRunningDispatcher) RunHHRaise(ctx context.Context) (*RaiseResult, error) {
	return nil, nil
}

func (m *mockRunningDispatcher) IsRunning(taskName string) bool {
	return taskName == m.runningTask
}

func TestTaskBadgeEndpoint(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	// 1. Idle task badge
	srv := NewServer(st, ServerConfig{
		ConfigDir:  t.TempDir(),
		Dispatcher: &mockRunningDispatcher{runningTask: ""},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/tasks/tg/badge", nil)
	req.SetPathValue("task", "tg")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /api/tasks/tg/badge, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="badge-tg"`) {
		t.Errorf("expected badge-tg in badge response, got %s", body)
	}

	// 2. Running task badge returns spinner and polling trigger
	srvRunning := NewServer(st, ServerConfig{
		ConfigDir:  t.TempDir(),
		Dispatcher: &mockRunningDispatcher{runningTask: TaskTelegram},
	})

	reqRun := httptest.NewRequest(http.MethodGet, "/api/tasks/tg/badge", nil)
	reqRun.SetPathValue("task", "tg")
	recRun := httptest.NewRecorder()
	srvRunning.ServeHTTP(recRun, reqRun)

	if recRun.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on running /api/tasks/tg/badge, got %d", recRun.Code)
	}
	bodyRun := recRun.Body.String()
	if !strings.Contains(bodyRun, "выполняется...") || !strings.Contains(bodyRun, "hx-trigger=\"every 1s\"") {
		t.Errorf("expected running spinner badge for tg, got %s", bodyRun)
	}
}

func TestDashboard_RunningTaskBadge(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir:  t.TempDir(),
		Dispatcher: &mockRunningDispatcher{runningTask: TaskTelegram},
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `<span id="badge-tg" class="status-badge checking" hx-get="api/tasks/tg/badge" hx-trigger="every 1s" hx-swap="outerHTML"><span class="spinner"></span> выполняется...</span>`) {
		t.Errorf("expected dashboard to render running badge for tg, got body:\n%s", body)
	}
}

func TestHealthAndStatusEndpoints(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req1 := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"status":"ok"`) {
		t.Errorf("unexpected /healthz response: %s", rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"pending_ads":2`) {
		t.Errorf("unexpected /status response: %s", rec2.Body.String())
	}
}

func TestSubpathRouting(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	reqRedirect := httptest.NewRequest(http.MethodGet, "/jobstack", nil)
	recRedirect := httptest.NewRecorder()
	srv.ServeHTTP(recRedirect, reqRedirect)
	if recRedirect.Code != http.StatusPermanentRedirect {
		t.Fatalf("expected redirect 308, got %d", recRedirect.Code)
	}
	if loc := recRedirect.Header().Get("Location"); loc != "/jobstack/" {
		t.Errorf("expected Location /jobstack/, got %s", loc)
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/jobstack/", nil)
	recDash := httptest.NewRecorder()
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /jobstack/, got %d", recDash.Code)
	}
	if !strings.Contains(recDash.Body.String(), "Jobstack") {
		t.Errorf("expected dashboard html on /jobstack/")
	}

	reqStatic := httptest.NewRequest(http.MethodGet, "/jobstack/static/style.css", nil)
	recStatic := httptest.NewRecorder()
	srv.ServeHTTP(recStatic, reqStatic)
	if recStatic.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /jobstack/static/style.css, got %d", recStatic.Code)
	}

	reqStatus := httptest.NewRequest(http.MethodGet, "/jobstack/status", nil)
	recStatus := httptest.NewRecorder()
	srv.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"pending_ads":2`) {
		t.Fatalf("expected valid status on /jobstack/status, got %d %s", recStatus.Code, recStatus.Body.String())
	}
}

func TestHeadHunterAuthStatus_NoCookies(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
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
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(context.Background(), "hh_cookies", "hhtoken=invalid-token")

	srv := NewServer(st, ServerConfig{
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
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req1 := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if !strings.Contains(rec1.Body.String(), "fail") {
		t.Errorf("expected dashboard to show 'fail' badge without cookies")
	}
	if !strings.Contains(rec1.Body.String(), "Куки HeadHunter не настроены") {
		t.Errorf("expected dashboard to show error message without cookies")
	}

	_ = st.SetSetting(context.Background(), "hh_cookies", "hhtoken=expired")
	req2 := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if !strings.Contains(rec2.Body.String(), "fail") {
		t.Errorf("expected dashboard to show 'fail' with invalid cookies, got %s", rec2.Body.String())
	}
}

func TestTelegramDashboard_StatusBadges(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Telegram") {
		t.Errorf("expected dashboard to contain Telegram card")
	}
	if !strings.Contains(body, "fail") {
		t.Errorf("expected Telegram badge to show fail when session is missing, got %s", body)
	}
}

func TestAIStatus_Endpoint(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/ai/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "status-badge") {
		t.Errorf("expected status-badge in /api/ai/status response, got %s", body)
	}
}

func TestAIDashboard_StatusBadges(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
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
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	digestText := "<b><a href=\"https://hh.ru/1\">Job 1</a></b>\n<b><a href=\"https://hh.ru/2\">Job 2</a></b>"
	_, err = st.SaveDigest(ctx, digestText, "pending_delivery")
	if err != nil {
		t.Fatalf("failed to save digest: %v", err)
	}

	srv := NewServer(st, ServerConfig{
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

func TestServer_Dashboard_PendingAds(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	req := httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "Очередь обработки (в долгу)") {
		t.Errorf("expected 'Очередь обработки (в долгу)' in dashboard body")
	}
	if !strings.Contains(body, "2 в очереди") {
		t.Errorf("expected '2 в очереди' in dashboard badge")
	}
	if !strings.Contains(body, "Marketing Lead") {
		t.Errorf("expected pending ad snippet in table")
	}
}

func TestServer_StatusCaching(t *testing.T) {
	st := setupServerTestStore(t)
	defer func() { _ = st.Close() }()

	srv := NewServer(st, ServerConfig{
		ConfigDir: t.TempDir(),
	})

	ctx := context.Background()
	snap1 := srv.getServiceStatus(ctx)
	if snap1.CheckedAt.IsZero() {
		t.Fatalf("expected non-zero CheckedAt in status snapshot")
	}

	snap2 := srv.getServiceStatus(ctx)
	if !snap1.CheckedAt.Equal(snap2.CheckedAt) {
		t.Errorf("expected cached status to return same CheckedAt, got %v vs %v", snap1.CheckedAt, snap2.CheckedAt)
	}

	// Invalidate via settings save
	form := strings.NewReader("hh_cookies=newtoken")
	req := httptest.NewRequest(http.MethodPost, "/settings/save", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	srv.statusMu.RLock()
	isZero := srv.cachedStatus.CheckedAt.IsZero()
	srv.statusMu.RUnlock()
	if !isZero {
		t.Errorf("expected cache to be invalidated after settings save")
	}
}

func TestServer_RunDaemon(t *testing.T) {
	dataDir := t.TempDir()
	configDir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	err := RunDaemon(ctx, dataDir, configDir, "127.0.0.1", "0")
	if err != nil {
		t.Fatalf("RunDaemon returned unexpected error: %v", err)
	}
}

