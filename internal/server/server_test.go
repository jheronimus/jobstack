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
	_ = st.SetSetting(ctx, "digest_template", "Daily Jobstack Digest")
	_ = st.SetSetting(ctx, "schedule", "09:00")

	// 2. Configure active provider
	_ = st.SaveProvider(ctx, db.Provider{
		Name:     "primary",
		Endpoint: "https://api.openai.com/v1",
		Model:    "gpt-4o-mini",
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
			ID:          "tg:1001:2",
			Fingerprint: "fp2",
			Source:      "telegram",
			Category:    "product",
			Payload:     `{"text":"Senior PM"}`,
			PublishedAt: time.Now().UTC(),
		},
	}
	if _, err := st.SaveRawAds(ctx, rawAds); err != nil {
		t.Fatalf("failed to save raw ads: %v", err)
	}

	return st
}

func TestRenderStatusReportNarrative(t *testing.T) {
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
	t.Logf("received body:\n%s", body)

	// Verify narrative sections
	expectedFragments := []string{
		"Сегодня",
		"Telegram",
		"gpt-4o-mini",
		"правила фильтрации",
		"правила и промпт ранжирования",
		"шаблон оформления",
		"2 постов", // from 2 raw ads in store
	}

	for _, fragment := range expectedFragments {
		if !strings.Contains(body, fragment) {
			t.Errorf("expected HTML body to contain %q, but it was missing", fragment)
		}
	}
}

func TestGetEditorEndpoints(t *testing.T) {
	st := setupTestStore(t)
	defer func() { _ = st.Close() }()

	srv := server.New(st, server.Config{
		ConfigDir: t.TempDir(),
	})

	sections := []string{
		"tg-channels",
		"tg-auth",
		"tg-bot",
		"hh-queries",
		"hh-cookies",
		"hh-automation",
		"ai",
		"schedule",
	}

	for _, sec := range sections {
		req := httptest.NewRequest(http.MethodGet, "/settings/editor?section="+sec, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected HTTP 200 on /settings/editor?section=%s, got %d", sec, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "editor-") {
			t.Errorf("expected editor container in response for %s, got: %s", sec, rec.Body.String())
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
	if !strings.Contains(recDash.Body.String(), "Jobstack Status") {
		t.Errorf("expected dashboard html on /jobstack/")
	}

	// 3. /jobstack/static/simple.min.css -> 200 OK
	reqStatic := httptest.NewRequest(http.MethodGet, "/jobstack/static/simple.min.css", nil)
	recStatic := httptest.NewRecorder()
	srv.ServeHTTP(recStatic, reqStatic)
	if recStatic.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on /jobstack/static/simple.min.css, got %d", recStatic.Code)
	}

	// 4. /jobstack/status -> 200 OK status json
	reqStatus := httptest.NewRequest(http.MethodGet, "/jobstack/status", nil)
	recStatus := httptest.NewRecorder()
	srv.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"pending_ads":2`) {
		t.Fatalf("expected valid status on /jobstack/status, got %d %s", recStatus.Code, recStatus.Body.String())
	}
}
