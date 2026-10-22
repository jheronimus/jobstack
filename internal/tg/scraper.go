package tg

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	htmlScriptStyleRegex = regexp.MustCompile(`(?is)<(?:script|style|svg|noscript)[^>]*>.*?</(?:script|style|svg|noscript)>`)
	htmlTagRegex         = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex      = regexp.MustCompile(`[^\S\r\n]+`)
	metaDescRegex        = regexp.MustCompile(`(?i)<meta\s+[^>]*(?:name|property)=["'](?:og:description|description)["'][^>]*content=["']([^"']*)["']`)
	metaDescAltRegex     = regexp.MustCompile(`(?i)<meta\s+[^>]*content=["']([^"']*)["'][^>]*(?:name|property)=["'](?:og:description|description)["']`)
)

// ScrapeWebText fetches an external URL via HTTP and extracts clean readable plain text from the HTML.
// If the rendered text is sparse (e.g. client-side SPAs), it falls back to OpenGraph/meta descriptions.
func ScrapeWebText(ctx context.Context, targetURL string) (string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", errors.New("empty URL")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("create http request: %w", err)
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru,en;q=0.9")

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch url: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("http status %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	body := string(bodyBytes)

	// Extract primary text
	text := extractReadableHTML(body)

	// If body text is too short, try OpenGraph / meta description
	if len([]rune(text)) < 50 {
		if meta := extractMetaDescription(body); meta != "" {
			text = meta
		}
	}

	if text == "" {
		return "", errors.New("no readable text found in page")
	}

	return limitRunes(text, 2500), nil
}

func extractReadableHTML(rawHTML string) string {
	noScripts := htmlScriptStyleRegex.ReplaceAllString(rawHTML, " ")
	noTags := htmlTagRegex.ReplaceAllString(noScripts, " ")
	unescaped := html.UnescapeString(noTags)

	lines := strings.Split(strings.ReplaceAll(unescaped, "\r\n", "\n"), "\n")
	var res []string
	for _, l := range lines {
		l = strings.TrimSpace(whitespaceRegex.ReplaceAllString(l, " "))
		if l != "" {
			res = append(res, l)
		}
	}
	return strings.Join(res, "\n")
}

func extractMetaDescription(rawHTML string) string {
	if m := metaDescRegex.FindStringSubmatch(rawHTML); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := metaDescAltRegex.FindStringSubmatch(rawHTML); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

func limitRunes(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return text
}
