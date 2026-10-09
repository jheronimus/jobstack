package hh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/hh"
)

func TestRaiseWithoutCookiesReturnsNil(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hh.New(st)
	res, err := a.Raise(ctx)
	if err != nil {
		t.Fatalf("Raise returned unexpected error: %v", err)
	}
	if res != nil {
		t.Errorf("expected nil result without cookies, got %+v", res)
	}
}

func TestCheckSessionStatus_NoCookies(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hh.New(st)
	status := a.CheckSessionStatus(ctx)
	if status.HasCookies {
		t.Error("expected HasCookies=false when cookies not set")
	}
	if status.IsAuthorized {
		t.Error("expected IsAuthorized=false when cookies not set")
	}
}

func TestRaise_Success(t *testing.T) {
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

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "hh_cookies", "hhtoken=test-token; _xsrf=test-xsrf")

	a := hh.NewWithBaseURL(st, server.URL)
	res, err := a.Raise(ctx)
	if err != nil {
		t.Fatalf("Raise failed: %v", err)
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

func TestCheckSessionStatus_ValidCookies(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/applicant/my_resumes" {
			_, _ = w.Write([]byte(`<html><body><div data-qa="resume">Resume 1</div></body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "hh_cookies", "hhtoken=valid-token")

	a := hh.NewWithBaseURL(st, server.URL)
	status := a.CheckSessionStatus(ctx)
	if !status.HasCookies {
		t.Error("expected HasCookies=true")
	}
	if !status.IsAuthorized {
		t.Error("expected IsAuthorized=true")
	}
}

func TestCheckSessionStatus_ExpiredCookies(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/applicant/my_resumes" {
			_, _ = w.Write([]byte(`<html><body><form data-qa="account-login-form"></form></body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "hh_cookies", "hhtoken=expired-token")

	a := hh.NewWithBaseURL(st, server.URL)
	status := a.CheckSessionStatus(ctx)
	if !status.HasCookies {
		t.Error("expected HasCookies=true")
	}
	if status.IsAuthorized {
		t.Error("expected IsAuthorized=false for expired session")
	}
}
