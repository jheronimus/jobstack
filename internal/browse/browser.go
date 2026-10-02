package browse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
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

// RaiseResumesBrowser executes resume raising via headless Chromium / chrome-headless-shell.
func RaiseResumesBrowser(ctx context.Context, cookiesRaw string) (*RaiseResult, error) {
	binPath := FindBrowserBinary()
	slog.Info("starting HeadHunter resume raise via browser automation", "binary", binPath)

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", "new"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"),
	)
	if binPath != "" {
		allocOpts = append(allocOpts, chromedp.ExecPath(binPath))
	}

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer cancelAlloc()

	taskCtx, cancelTask := chromedp.NewContext(allocCtx)
	defer cancelTask()

	// 1. Navigate to hh.ru to set cookies
	if err := chromedp.Run(taskCtx, chromedp.Navigate("https://hh.ru/")); err != nil {
		return nil, fmt.Errorf("navigate home: %w", err)
	}

	// 2. Set all cookies in browser context
	if err := setBrowserCookies(taskCtx, cookiesRaw); err != nil {
		slog.Warn("notice setting browser cookies", "error", err)
	}

	// 3. Navigate to my_resumes
	var pageTitle string
	var currentURL string
	if err := chromedp.Run(taskCtx,
		chromedp.Navigate("https://hh.ru/applicant/my_resumes"),
		chromedp.Sleep(4*time.Second),
		chromedp.Title(&pageTitle),
		chromedp.Location(&currentURL),
	); err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	slog.Info("loaded my_resumes page in browser", "title", pageTitle, "url", currentURL)

	if strings.Contains(currentURL, "/account/login") || strings.Contains(currentURL, "/account/captcha") {
		return nil, errors.New("headhunter session expired or captcha triggered in browser")
	}

	// 4. Find all update buttons
	var nodes []*cdp.Node
	_ = chromedp.Run(taskCtx, chromedp.Nodes(`[data-qa*="resume-update-button"]`, &nodes, chromedp.ByQueryAll))

	discovered := len(nodes)
	actionable := 0
	raised := 0

	slog.Info("discovered resume update buttons", "count", discovered)

	for i := 0; i < discovered; i++ {
		selector := fmt.Sprintf(`(//button[contains(@data-qa, 'resume-update-button')])[%d]`, i+1)
		var btnText string
		_ = chromedp.Run(taskCtx,
			chromedp.Text(selector, &btnText, chromedp.BySearch),
		)

		slog.Info("evaluating resume button", "index", i+1, "text", btnText)

		if strings.Contains(btnText, "Поднять") || strings.Contains(btnText, "Обновить") || strings.Contains(btnText, "автоматически") || btnText == "" {
			actionable++
			slog.Info("clicking actionable raise button", "index", i+1, "label", btnText)
			clickErr := chromedp.Run(taskCtx,
				chromedp.Click(selector, chromedp.BySearch),
				chromedp.Sleep(3*time.Second),
			)
			if clickErr == nil {
				raised++
			} else {
				slog.Warn("failed to click resume button", "index", i+1, "error", clickErr)
			}
		}
	}

	res := &RaiseResult{
		Discovered: discovered,
		Actionable: actionable,
		Raised:     raised,
		Message:    fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия %d, успешно поднято %d (через браузер).", discovered, actionable, raised),
	}
	slog.Info("HeadHunter browser raise finished", "discovered", discovered, "actionable", actionable, "raised", raised)
	return res, nil
}

func setBrowserCookies(ctx context.Context, raw string) error {
	if raw == "" {
		return nil
	}

	var cookieList []struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Domain string `json:"domain"`
		Path   string `json:"path"`
	}

	if strings.HasPrefix(strings.TrimSpace(raw), "[") {
		if err := json.Unmarshal([]byte(raw), &cookieList); err == nil {
			for _, c := range cookieList {
				domain := c.Domain
				if domain == "" {
					domain = ".hh.ru"
				}
				path := c.Path
				if path == "" {
					path = "/"
				}
				expr := network.SetCookie(c.Name, c.Value).WithDomain(domain).WithPath(path)
				_ = chromedp.Run(ctx, expr)
			}
			return nil
		}
	}

	parts := strings.Split(raw, ";")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if idx := strings.Index(p, "="); idx > 0 {
			k := strings.TrimSpace(p[:idx])
			v := strings.TrimSpace(p[idx+1:])
			expr := network.SetCookie(k, v).WithDomain(".hh.ru").WithPath("/")
			_ = chromedp.Run(ctx, expr)
		}
	}
	return nil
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

