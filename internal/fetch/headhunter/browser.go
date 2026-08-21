package headhunter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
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
		"chromium",
		"chromium-browser",
		"google-chrome",
		"google-chrome-stable",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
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
