package browse_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobstack/internal/browse"
)

func TestHumanSession_WarmupAndHeaders(t *testing.T) {
	ctx := context.Background()

	var visitedPaths []string
	var receivedUserAgents []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visitedPaths = append(visitedPaths, r.URL.Path)
		receivedUserAgents = append(receivedUserAgents, r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><h1>HeadHunter</h1></body></html>`))
	}))
	defer server.Close()

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   server.URL,
		Cookies:   "hhtoken=test-token; hhuid=test-uid",
		FastSleep: true, // fast mode for unit testing
	})

	err := session.Warmup(ctx)
	if err != nil {
		t.Fatalf("Warmup failed: %v", err)
	}

	if len(visitedPaths) < 2 {
		t.Errorf("expected multi-step warmup trail, got paths: %v", visitedPaths)
	}

	if len(receivedUserAgents) == 0 || !strings.Contains(receivedUserAgents[0], "Mozilla/5.0") {
		t.Errorf("expected realistic modern browser User-Agent, got: %v", receivedUserAgents)
	}
}

func TestRaiseResumes_Success(t *testing.T) {
	ctx := context.Background()

	raiseCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/applicant/my_resumes" {
			_, _ = w.Write([]byte(`
			<html><body>
				<div data-qa="resume" data-qa-id="12345">
					<h3>Product Manager</h3>
					<button data-qa="resume-update-button" data-resume-id="12345">Поднять в поиске</button>
				</div>
				<div data-qa="resume" data-qa-id="67890">
					<h3>CPO</h3>
					<span>Поднято недавно</span>
				</div>
			</body></html>
			`))
			return
		}
		if strings.Contains(r.URL.Path, "touch") || strings.Contains(r.URL.RawQuery, "resume=12345") {
			raiseCalled = true
			_, _ = w.Write([]byte(`{"status": "ok"}`))
			return
		}
		_, _ = w.Write([]byte(`<html><body>Main Page</body></html>`))
	}))
	defer server.Close()

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   server.URL,
		Cookies:   "hhtoken=token; _xsrf=test-xsrf",
		FastSleep: true,
	})

	res, err := session.RaiseResumes(ctx)
	if err != nil {
		t.Fatalf("RaiseResumes failed: %v", err)
	}

	if res.Discovered != 2 {
		t.Errorf("expected 2 discovered resumes, got %d", res.Discovered)
	}
	if res.Actionable != 1 {
		t.Errorf("expected 1 actionable resume, got %d", res.Actionable)
	}
	if res.Raised != 1 {
		t.Errorf("expected 1 raised resume, got %d", res.Raised)
	}
	if !raiseCalled {
		t.Error("expected raise HTTP call to be executed")
	}
}

func TestCheckAuth_EmptyCookies(t *testing.T) {
	ctx := context.Background()
	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   "https://hh.ru",
		Cookies:   "",
		FastSleep: true,
	})

	authorized, msg, err := session.CheckAuth(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if authorized {
		t.Error("expected unauthorized with empty cookies")
	}
	if !strings.Contains(msg, "Куки не настроены") {
		t.Errorf("expected missing cookies message, got: %s", msg)
	}
}

func TestCheckAuth_ExpiredCookies(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`
		<html>
		<body>
			<form data-qa="account-login-form" action="/account/login" method="post">
				<input name="login" type="text">
			</form>
		</body>
		</html>
		`))
	}))
	defer server.Close()

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   server.URL,
		Cookies:   "hhtoken=expired-token",
		FastSleep: true,
	})

	authorized, msg, err := session.CheckAuth(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if authorized {
		t.Error("expected unauthorized when login form is returned")
	}
	if !strings.Contains(msg, "Сессия истекла") {
		t.Errorf("expected session expired message, got: %s", msg)
	}
}

func TestCheckAuth_ValidCookies(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`
		<html>
		<body>
			<div data-qa="resume" data-qa-id="12345">
				<h3>Product Manager</h3>
			</div>
		</body>
		</html>
		`))
	}))
	defer server.Close()

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   server.URL,
		Cookies:   "hhtoken=valid-token; hhuid=valid-uid",
		FastSleep: true,
	})

	authorized, msg, err := session.CheckAuth(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !authorized {
		t.Error("expected authorized when valid resumes page is returned")
	}
	if !strings.Contains(msg, "активна и авторизована") {
		t.Errorf("expected active session message, got: %s", msg)
	}
}

func TestCheckAuth_JSONCookiesWithDomain(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`
		<html>
		<body>
			<div data-qa="resume" data-qa-id="12345">
				<h3>Product Manager</h3>
			</div>
		</body>
		</html>
		`))
	}))
	defer server.Close()

	jsonCookies := `[
		{"name": "hhtoken", "value": "valid-token", "domain": ".hh.ru", "path": "/"},
		{"name": "_xsrf", "value": "test-xsrf-token", "domain": ".hh.ru", "path": "/"}
	]`

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   server.URL,
		Cookies:   jsonCookies,
		FastSleep: true,
	})

	authorized, msg, err := session.CheckAuth(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !authorized {
		t.Errorf("expected authorized with JSON cookies, got msg: %s", msg)
	}
}

func TestFindBrowserBinary(t *testing.T) {
	bin := browse.FindBrowserBinary()
	// On this system, Chromium or another browser should be detectable if installed
	if browse.HasBrowserBinary() && bin == "" {
		t.Error("expected non-empty binary path when HasBrowserBinary is true")
	}
}


