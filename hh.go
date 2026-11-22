package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const (
	defaultHHBaseURL = "https://hh.ru"
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

var (
	ErrSessionExpired = errors.New("session expired or unauthenticated")
	ErrBotChallenge   = errors.New("headhunter bot protection / captcha encountered")
)

func isBotChallenge(resp *http.Response, body string) bool {
	if resp != nil {
		if resp.Request != nil && resp.Request.URL != nil {
			path := strings.ToLower(resp.Request.URL.Path)
			if strings.Contains(path, "/captcha") || strings.Contains(path, "/robot") {
				return true
			}
		}
		if resp.Header.Get("Server") == "ddos-guard" && len(strings.TrimSpace(body)) < 200 && !strings.Contains(body, "<html") {
			return true
		}
	}
	return strings.Contains(body, "Подтвердите, что вы не робот") ||
		strings.Contains(body, "action=\"/account/captcha\"") ||
		strings.Contains(body, "captcha.hh.ru") ||
		strings.Contains(body, "data-qa=\"captcha\"")
}

// HHClient interacts directly with HeadHunter web endpoints.
type HHClient struct {
	BaseURL          string
	Cookies          string
	FastSleep        bool
	effectiveBaseURL string
	cookieHeader     string
	xsrfToken        string
	httpClient       *http.Client
}

// NewHHClient creates a new HeadHunter client configured with the provided cookies.
func NewHHClient(cookies string) *HHClient {
	return NewHHClientWithBaseURL(defaultHHBaseURL, cookies)
}

// NewHHClientWithBaseURL creates a HeadHunter client pointing to a custom URL (useful for testing).
func NewHHClientWithBaseURL(baseURL, cookies string) *HHClient {
	if baseURL == "" {
		baseURL = defaultHHBaseURL
	}
	c := &HHClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Cookies: cookies,
	}
	c.initHTTPClient()
	return c
}

func (c *HHClient) parseCookies() {
	if c.Cookies == "" {
		return
	}

	var cookieList []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if strings.HasPrefix(strings.TrimSpace(c.Cookies), "[") {
		if err := json.Unmarshal([]byte(c.Cookies), &cookieList); err == nil {
			var parts []string
			for _, item := range cookieList {
				if item.Name == "" || item.Value == "" {
					continue
				}
				parts = append(parts, fmt.Sprintf("%s=%s", item.Name, item.Value))
				if item.Name == "_xsrf" {
					c.xsrfToken = item.Value
				}
			}
			c.cookieHeader = strings.Join(parts, "; ")
			return
		}
	}

	var parts []string
	for p := range strings.SplitSeq(c.Cookies, ";") {
		p = strings.TrimSpace(p)
		if idx := strings.Index(p, "="); idx > 0 {
			k := strings.TrimSpace(p[:idx])
			v := strings.TrimSpace(p[idx+1:])
			parts = append(parts, fmt.Sprintf("%s=%s", k, v))
			if k == "_xsrf" {
				c.xsrfToken = v
			}
		}
	}
	c.cookieHeader = strings.Join(parts, "; ")
}

func (c *HHClient) initHTTPClient() {
	c.parseCookies()

	jar, _ := cookiejar.New(nil)
	c.httpClient = &http.Client{
		Jar:     jar,
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if c.cookieHeader != "" {
				req.Header.Set("Cookie", c.cookieHeader)
			}
			for k, vv := range via[0].Header {
				if strings.HasPrefix(strings.ToLower(k), "sec-") || k == "User-Agent" || k == "Accept" || k == "Accept-Language" {
					for _, v := range vv {
						req.Header.Set(k, v)
					}
				}
			}
			return nil
		},
	}
}

func (c *HHClient) resolveURL(pathOrURL string) string {
	if strings.HasPrefix(pathOrURL, "http://") || strings.HasPrefix(pathOrURL, "https://") {
		return pathOrURL
	}
	base := c.effectiveBaseURL
	if base == "" {
		base = c.BaseURL
	}
	return base + "/" + strings.TrimPrefix(pathOrURL, "/")
}

func (c *HHClient) doGet(ctx context.Context, pathOrURL string, referer string) (string, error) {
	targetURL := c.resolveURL(pathOrURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	c.applyHeaders(req, referer)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	content := string(b)
	if isBotChallenge(resp, content) {
		return "", ErrBotChallenge
	}

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return "", ErrSessionExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d for %q", resp.StatusCode, targetURL)
	}

	if resp.Request != nil && resp.Request.URL != nil {
		c.effectiveBaseURL = resp.Request.URL.Scheme + "://" + resp.Request.URL.Host
	}

	return content, nil
}

func (c *HHClient) doPost(ctx context.Context, pathOrURL string, referer string, form url.Values) (string, error) {
	targetURL := c.resolveURL(pathOrURL)

	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bodyReader)
	if err != nil {
		return "", err
	}
	c.applyHeaders(req, referer)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if c.xsrfToken != "" {
		req.Header.Set("X-Xsrftoken", c.xsrfToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	content := string(b)
	if isBotChallenge(resp, content) {
		return "", ErrBotChallenge
	}

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return "", ErrSessionExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d for %q", resp.StatusCode, targetURL)
	}

	return content, nil
}

func (c *HHClient) applyHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("sec-ch-ua", `"Chromium";v="134", "Not:A-Brand";v="24", "Google Chrome";v="134"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"macOS"`)
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-site", "same-origin")
	if c.cookieHeader != "" {
		req.Header.Set("Cookie", c.cookieHeader)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

func (c *HHClient) dwell(minSec, maxSec float64) {
	if c.FastSleep {
		return
	}
	diff := maxSec - minSec
	if diff <= 0 {
		time.Sleep(time.Duration(minSec * float64(time.Second)))
		return
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(1000))
	dwell := minSec + (diff * float64(n.Int64()) / 1000.0)
	time.Sleep(time.Duration(dwell * float64(time.Second)))
}
