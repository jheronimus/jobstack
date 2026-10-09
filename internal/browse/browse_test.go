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

func TestFindBrowserBinary(t *testing.T) {
	bin := browse.FindBrowserBinary()
	// On this system, Chromium or another browser should be detectable if installed
	if browse.HasBrowserBinary() && bin == "" {
		t.Error("expected non-empty binary path when HasBrowserBinary is true")
	}
}


