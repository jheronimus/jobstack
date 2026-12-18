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
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}

	_ = st.SetSetting(ctx, "schedule", "09:00")
	_ = st.SetSetting(ctx, "telegram_channels", `["chan1", "chan2"]`)
	_ = st.SetSetting(ctx, "hh_queries", "product manager\nмаркетолог")
	_ = st.SetSetting(ctx, "ai_look_for", "Product Manager")

	_, _ = st.SaveRawAds(ctx, []RawAd{
		{ID: "tg:1001:1", Source: "telegram", Payload: `{"text":"Marketing Lead"}`, PublishedAt: time.Now().UTC()},
		{ID: "hh:2002", Source: "headhunter", Payload: `{"name":"Senior PM"}`, PublishedAt: time.Now().UTC()},
	})

	now := time.Now().UTC()
	_ = st.SaveJob(ctx, Job{
		AdsID: "tg:1001:1", Title: "Head of Product", Employer: "Acme Corp",
		WorkMode: "remote", Country: "Russia", Town: "Moscow", Salary: "350 000 ₽",
		FitReason: "Great leadership match", IsTargetRole: true, IsEligible: true, EvaluatedAt: &now,
	})
	_, _ = st.SaveDigest(ctx, "Sample Daily Digest Content", "delivered")
	return st
}

func TestServer_PagesAndTabs(t *testing.T) {
	st := setupServerTestStore(t)
	defer st.Close()
	srv := NewServer(st, ServerConfig{ConfigDir: t.TempDir()})

	cases := []struct {
		name        string
		path        string
		wantContain []string
	}{
		{
			name: "dashboard shows status and pending ads",
			path: "/?tab=dashboard",
			wantContain: []string{
				"Jobstack", "?tab=digest", "Telegram (сбор и скоринг)",
				"HeadHunter (сбор и скоринг)", "Куки HeadHunter не настроены",
				"Очередь обработки (в долгу)", "2 в очереди", "Marketing Lead",
			},
		},
		{
			name:        "digest tab shows jobs",
			path:        "/?tab=digest",
			wantContain: []string{"Последний сформированный дайджест", "Head of Product", "Acme Corp", "350 000 ₽"},
		},
		{
			name:        "telegram tab",
			path:        "/?tab=telegram",
			wantContain: []string{"telegram_token", "telegram_chat_id", "tg_api_id"},
		},
		{
			name:        "headhunter tab",
			path:        "/?tab=headhunter",
			wantContain: []string{"hh_cookies", "hh_queries", "hh_raise_enabled"},
		},
		{
			name:        "settings tab",
			path:        "/?tab=settings",
			wantContain: []string{"Критерии поиска и оценки", "ai_look_for", "endpoint", "system1_model"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tc.path, rec.Code)
			}
			body := rec.Body.String()
			for _, sub := range tc.wantContain {
				if !strings.Contains(body, sub) {
					t.Errorf("GET %s missing %q", tc.path, sub)
				}
			}
		})
	}

	t.Run("pending_delivery digest badge", func(t *testing.T) {
		ctx := t.Context()
		st2, _ := OpenInMemory(ctx)
		defer st2.Close()
		_, _ = st2.SaveDigest(ctx, `<b><a href="https://hh.ru/1">Job 1</a></b>\n<b><a href="https://hh.ru/2">Job 2</a></b>`, "pending_delivery")

		srv2 := NewServer(st2, ServerConfig{ConfigDir: t.TempDir()})
		rec := httptest.NewRecorder()
		srv2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?tab=dashboard", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ожидает отправки (2 вакансий)") {
			t.Errorf("expected pending delivery count in dashboard, got %d", rec.Code)
		}
	})
}

func TestServer_EndpointsAndSubpath(t *testing.T) {
	st := setupServerTestStore(t)
	defer st.Close()
	srv := NewServer(st, ServerConfig{ConfigDir: t.TempDir()})

	cases := []struct {
		path        string
		wantCode    int
		wantHeader  string
		wantContain string
	}{
		{"/healthz", http.StatusOK, "", `"status":"ok"`},
		{"/status", http.StatusOK, "", `"pending_ads":2`},
		{"/jobstack", http.StatusPermanentRedirect, "Location:/jobstack/", ""},
		{"/jobstack/", http.StatusOK, "", "Jobstack"},
		{"/jobstack/static/style.css", http.StatusOK, "", ""},
		{"/jobstack/status", http.StatusOK, "", `"pending_ads":2`},
		{"/api/hh/auth/status", http.StatusOK, "", "Без куки"},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("GET %s = %d, want %d", tc.path, rec.Code, tc.wantCode)
			}
			if tc.wantHeader != "" {
				k, v, _ := strings.Cut(tc.wantHeader, ":")
				if got := rec.Header().Get(k); got != v {
					t.Errorf("header %s = %q, want %q", k, got, v)
				}
			}
			if tc.wantContain != "" && !strings.Contains(rec.Body.String(), tc.wantContain) {
				t.Errorf("body missing %q: %s", tc.wantContain, rec.Body.String())
			}
		})
	}
}

type stubTaskDispatcher struct {
	runningTask string
}

func (m *stubTaskDispatcher) Trigger(context.Context, string) error            { return nil }
func (m *stubTaskDispatcher) Run(context.Context, string) error                { return nil }
func (m *stubTaskDispatcher) RunHHRaise(context.Context) (*RaiseResult, error) { return nil, nil }
func (m *stubTaskDispatcher) IsRunning(task string) bool                       { return task == m.runningTask }

func TestServer_TriggersAndBadges(t *testing.T) {
	st := setupServerTestStore(t)
	defer st.Close()

	srv := NewServer(st, ServerConfig{ConfigDir: t.TempDir(), Dispatcher: &stubTaskDispatcher{}})

	for _, ep := range []struct{ url, badge string }{
		{"/api/tg", "badge-tg"},
		{"/api/hh", "badge-hh"},
		{"/api/trigger-digest", "badge-digest"},
		{"/api/hh/raise", "badge-hh_raise"},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ep.url, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "status-banner") || !strings.Contains(body, ep.badge) {
			t.Errorf("POST %s = %d, body=%s", ep.url, rec.Code, body)
		}
	}

	t.Run("task badge idle vs running", func(t *testing.T) {
		idleSrv := NewServer(st, ServerConfig{ConfigDir: t.TempDir(), Dispatcher: &stubTaskDispatcher{}})
		recIdle := httptest.NewRecorder()
		reqIdle := httptest.NewRequest(http.MethodGet, "/api/tasks/tg/badge", nil)
		reqIdle.SetPathValue("task", "tg")
		idleSrv.ServeHTTP(recIdle, reqIdle)
		if recIdle.Code != http.StatusOK || !strings.Contains(recIdle.Body.String(), `id="badge-tg"`) {
			t.Errorf("idle badge = %d %s", recIdle.Code, recIdle.Body.String())
		}

		runSrv := NewServer(st, ServerConfig{ConfigDir: t.TempDir(), Dispatcher: &stubTaskDispatcher{runningTask: TaskTelegram}})
		recRun := httptest.NewRecorder()
		reqRun := httptest.NewRequest(http.MethodGet, "/api/tasks/tg/badge", nil)
		reqRun.SetPathValue("task", "tg")
		runSrv.ServeHTTP(recRun, reqRun)
		if recRun.Code != http.StatusOK || !strings.Contains(recRun.Body.String(), "выполняется...") {
			t.Errorf("running badge = %d %s", recRun.Code, recRun.Body.String())
		}
	})
}

func TestServer_SettingsSave(t *testing.T) {
	st := setupServerTestStore(t)
	defer st.Close()
	srv := NewServer(st, ServerConfig{ConfigDir: t.TempDir()})

	form := strings.NewReader("schedule=13%3A45")
	req := httptest.NewRequest(http.MethodPost, "/settings/save", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /settings/save = %d, want 200", rec.Code)
	}
	if got, _ := st.GetSetting(t.Context(), "schedule"); got != "13:45" {
		t.Errorf("saved schedule = %q, want 13:45", got)
	}
}

func TestRunDaemon(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if err := RunDaemon(ctx, t.TempDir(), t.TempDir(), "127.0.0.1", "0"); err != nil {
		t.Fatalf("RunDaemon: %v", err)
	}
}
