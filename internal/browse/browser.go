package browse

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// FindBrowserBinary returns the path to the best available headless browser binary.
func FindBrowserBinary() string {
	candidates := []string{
		"chrome-headless-shell",
		"/usr/local/bin/chrome-headless-shell",
		"/opt/chrome-headless-shell-linux64/chrome-headless-shell",
		"/opt/chrome-headless-shell-linux-arm64/chrome-headless-shell",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Applications/Chromium.app/Contents/MacOS/Chromium"),
			filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome"),
			filepath.Join(home, "Applications/Brave Browser.app/Contents/MacOS/Brave Browser"),
		)
		if matches, err := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/*/chrome-headless-shell-linux64/chrome-headless-shell")); err == nil {
			candidates = append(candidates, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/*/chrome-headless-shell-mac-arm64/chrome-headless-shell")); err == nil {
			candidates = append(candidates, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/*/chrome-headless-shell-mac-x64/chrome-headless-shell")); err == nil {
			candidates = append(candidates, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/*/chrome-linux64/chrome")); err == nil {
			candidates = append(candidates, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/*/chrome-mac/Chromium.app/Contents/MacOS/Chromium")); err == nil {
			candidates = append(candidates, matches...)
		}
	}

	for _, c := range candidates {
		if path, err := exec.LookPath(c); err == nil {
			return path
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

// HasBrowserBinary checks if a headless browser or Chromium binary is available.
func HasBrowserBinary() bool {
	return FindBrowserBinary() != ""
}

var (
	htmlScriptStyleRegex = regexp.MustCompile(`(?is)<(?:script|style|svg|noscript)[^>]*>.*?</(?:script|style|svg|noscript)>`)
	htmlTagRegex         = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex      = regexp.MustCompile(`[^\S\r\n]+`)
)

// FetchWebpageText retrieves and extracts clean readable text from a URL.
// It first attempts a lightweight HTTP GET request, falling back to headless
// browser automation if JavaScript rendering is required (e.g. Notion, SPAs).
func FetchWebpageText(ctx context.Context, targetURL string) (string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", errors.New("empty URL")
	}

	// 1. Fast HTTP GET
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("create http request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru,en;q=0.9")

	client := &http.Client{
		Timeout: 7 * time.Second,
	}

	resp, err := client.Do(req)
	var httpBody string
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			lr := io.LimitReader(resp.Body, 512*1024)
			if b, err := io.ReadAll(lr); err == nil {
				httpBody = string(b)
			}
		}
	}

	// If HTTP GET produced good text, extract and return
	if httpBody != "" {
		text := extractReadableHTML(httpBody)
		if len([]rune(text)) >= 150 && !isSPARootStub(httpBody) {
			return limitTextLength(text, 3500), nil
		}
	}

	// 2. Headless Browser Fallback for SPAs / JavaScript pages
	binPath := FindBrowserBinary()
	if binPath == "" {
		if httpBody != "" {
			return limitTextLength(extractReadableHTML(httpBody), 3500), nil
		}
		return "", fmt.Errorf("http fetch failed and no headless browser binary available: %w", err)
	}

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", "new"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"),
		chromedp.ExecPath(binPath),
	)

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer cancelAlloc()

	taskCtx, cancelTask := chromedp.NewContext(allocCtx)
	defer cancelTask()

	browserCtx, cancelTimeout := context.WithTimeout(taskCtx, 12*time.Second)
	defer cancelTimeout()

	var renderedText string
	err = chromedp.Run(browserCtx,
		chromedp.Navigate(targetURL),
		chromedp.Sleep(2*time.Second),
		chromedp.Evaluate(`document.body ? document.body.innerText : ""`, &renderedText),
	)
	if err != nil {
		if httpBody != "" {
			return limitTextLength(extractReadableHTML(httpBody), 3500), nil
		}
		return "", fmt.Errorf("browser fetch failed: %w", err)
	}

	cleanedText := cleanExtractedText(renderedText)
	if len([]rune(cleanedText)) < 30 && httpBody != "" {
		cleanedText = extractReadableHTML(httpBody)
	}

	return limitTextLength(cleanedText, 3500), nil
}

func extractReadableHTML(rawHTML string) string {
	noScripts := htmlScriptStyleRegex.ReplaceAllString(rawHTML, " ")
	noTags := htmlTagRegex.ReplaceAllString(noScripts, " ")
	unescaped := html.UnescapeString(noTags)
	return cleanExtractedText(unescaped)
}

func cleanExtractedText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	var res []string
	for _, l := range lines {
		l = strings.TrimSpace(whitespaceRegex.ReplaceAllString(l, " "))
		if l != "" {
			res = append(res, l)
		}
	}
	return strings.Join(res, "\n")
}

func isSPARootStub(htmlStr string) bool {
	lower := strings.ToLower(htmlStr)
	return strings.Contains(lower, `<div id="root"></div>`) ||
		strings.Contains(lower, `<div id="app"></div>`) ||
		strings.Contains(lower, `__next_data__`) ||
		strings.Contains(lower, `enable javascript`)
}

func limitTextLength(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return text
}

