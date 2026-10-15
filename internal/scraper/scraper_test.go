package scraper_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/scraper"
)

func TestGetText_ExtractsReadableText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		html := `
		<!DOCTYPE html>
		<html>
		<head>
			<title>Job Posting</title>
			<style>body { font-family: sans-serif; }</style>
			<script>console.log("tracking");</script>
		</head>
		<body>
			<nav>Skip this nav</nav>
			<h1>Product Marketing Manager</h1>
			<p>We are looking for a senior PMM to lead go-to-market.</p>
			<ul>
				<li>5+ years experience</li>
				<li>Strong analytical skills &amp; SQL</li>
			</ul>
		</body>
		</html>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	text, err := scraper.GetText(ctx, server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if strings.Contains(text, "console.log") {
		t.Errorf("expected script content to be removed, got: %s", text)
	}
	if strings.Contains(text, "font-family") {
		t.Errorf("expected style content to be removed, got: %s", text)
	}
	if !strings.Contains(text, "Product Marketing Manager") {
		t.Errorf("expected title in extracted text, got: %s", text)
	}
	if !strings.Contains(text, "Strong analytical skills & SQL") {
		t.Errorf("expected unescaped HTML entity '&', got: %s", text)
	}
}

func TestGetText_MetaDescriptionFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		html := `
		<!DOCTYPE html>
		<html>
		<head>
			<meta property="og:description" content="Senior Content Lead at FinTech startup. Remote anywhere.">
		</head>
		<body>
			<div id="root"></div>
		</body>
		</html>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	text, err := scraper.GetText(ctx, server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := "Senior Content Lead at FinTech startup. Remote anywhere."
	if text != expected {
		t.Errorf("expected meta description %q, got %q", expected, text)
	}
}

func TestGetText_EmptyURL(t *testing.T) {
	_, err := scraper.GetText(context.Background(), "")
	if err == nil {
		t.Error("expected error for empty URL, got nil")
	}
}
