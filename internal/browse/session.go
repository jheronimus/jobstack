package browse

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const defaultHHBaseURL = "https://hh.ru"

// SessionConfig configures human session emulation.
type SessionConfig struct {
	BaseURL   string
	Cookies   string // JSON array or semi-colon separated string
	FastSleep bool   // Skips delays for unit testing
}

// HumanSession emulates a real human desktop browser session with realistic headers, cookies, and jitter.
type HumanSession struct {
	cfg             SessionConfig
	baseURL         string
	client          *http.Client
	xsrfToken       string
	rawCookieHeader string
	lastVisited     string
}

// NewHumanSession creates and initializes a new human session.
func NewHumanSession(cfg SessionConfig) *HumanSession {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = defaultHHBaseURL
	}

	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(baseURL)

	sess := &HumanSession{
		cfg:     cfg,
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Jar:     jar,
			Timeout: 30 * time.Second,
		},
	}

	sess.loadCookies(u, cfg.Cookies)
	return sess
}

func (s *HumanSession) loadCookies(u *url.URL, raw string) {
	if raw == "" {
		return
	}

	var pairs []string

	// Try JSON array format [{"name": "...", "value": "...", "domain": "...", "path": "..."}, ...]
	var cookieList []struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Domain string `json:"domain"`
		Path   string `json:"path"`
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "[") {
		if err := json.Unmarshal([]byte(raw), &cookieList); err == nil {
			for _, c := range cookieList {
				path := c.Path
				if path == "" {
					path = "/"
				}
				domain := strings.TrimPrefix(c.Domain, ".")
				if domain == "" && u != nil && net.ParseIP(u.Hostname()) == nil && u.Hostname() != "localhost" {
					domain = u.Hostname()
				}

				hc := &http.Cookie{
					Name:   c.Name,
					Value:  c.Value,
					Path:   path,
					Domain: domain,
				}

				if u != nil {
					targetURL := u
					if domain != "" && !strings.EqualFold(domain, u.Hostname()) {
						scheme := u.Scheme
						if scheme == "" {
							scheme = "https"
						}
						targetURL = &url.URL{
							Scheme: scheme,
							Host:   domain,
							Path:   "/",
						}
					}
					s.client.Jar.SetCookies(targetURL, []*http.Cookie{hc})
				}

				pairs = append(pairs, fmt.Sprintf("%s=%s", c.Name, c.Value))
				if c.Name == "_xsrf" {
					s.xsrfToken = c.Value
				}
			}
			s.rawCookieHeader = strings.Join(pairs, "; ")
			return
		}
	}

	// Standard key=value; key2=val2 string
	parts := strings.Split(raw, ";")
	var defaultDomain string
	if u != nil && net.ParseIP(u.Hostname()) == nil && u.Hostname() != "localhost" {
		defaultDomain = u.Hostname()
	}

	var httpCookies []*http.Cookie
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if idx := strings.Index(p, "="); idx > 0 {
			k := strings.TrimSpace(p[:idx])
			v := strings.TrimSpace(p[idx+1:])
			httpCookies = append(httpCookies, &http.Cookie{
				Name:   k,
				Value:  v,
				Path:   "/",
				Domain: defaultDomain,
			})
			pairs = append(pairs, fmt.Sprintf("%s=%s", k, v))
			if k == "_xsrf" {
				s.xsrfToken = v
			}
		}
	}
	if u != nil {
		s.client.Jar.SetCookies(u, httpCookies)
	}
	s.rawCookieHeader = strings.Join(pairs, "; ")
}

// CheckAuth tests whether the current session cookies are valid by requesting /applicant/my_resumes.
func (s *HumanSession) CheckAuth(ctx context.Context) (bool, string, error) {
	if s.cfg.Cookies == "" {
		return false, "Куки не настроены", nil
	}

	htmlContent, err := s.Get(ctx, "/applicant/my_resumes", s.baseURL+"/")
	if err != nil {
		return false, fmt.Sprintf("Ошибка подключения к HeadHunter: %v", err), err
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") ||
		strings.Contains(htmlContent, "action=\"/account/login\"") ||
		strings.Contains(htmlContent, "data-qa=\"account-captcha-form\"") {
		return false, "Сессия истекла или не авторизована, обновите куки", nil
	}

	return true, "Сессия HeadHunter активна и авторизована", nil
}

// Warmup simulates a human opening the home page and an intermediate search page.
func (s *HumanSession) Warmup(ctx context.Context) error {
	slog.Info("starting human session warmup trail")

	// 1. Visit main page
	_, err := s.Get(ctx, "/", "")
	if err != nil {
		return fmt.Errorf("warmup home: %w", err)
	}
	s.Dwell(1.5, 3.5)

	// 2. Visit intermediate search page
	_, err = s.Get(ctx, "/search/vacancy?text=product+manager", s.baseURL+"/")
	if err != nil {
		slog.Warn("warmup search intermediate notice", "error", err)
	}
	s.Dwell(2.0, 4.0)

	return nil
}

// Get executes a humanized GET request with realistic headers.
func (s *HumanSession) Get(ctx context.Context, pathOrURL string, referer string) (string, error) {
	targetURL := pathOrURL
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		targetURL = s.baseURL + "/" + strings.TrimPrefix(pathOrURL, "/")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}

	s.applyHumanHeaders(req, referer)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	s.lastVisited = targetURL
	return string(bodyBytes), nil
}

// Post executes a humanized POST request.
func (s *HumanSession) Post(ctx context.Context, pathOrURL string, referer string, form url.Values) (string, error) {
	targetURL := pathOrURL
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		targetURL = s.baseURL + "/" + strings.TrimPrefix(pathOrURL, "/")
	}

	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bodyReader)
	if err != nil {
		return "", err
	}

	s.applyHumanHeaders(req, referer)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	if s.xsrfToken != "" {
		req.Header.Set("X-Xsrftoken", s.xsrfToken)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	s.lastVisited = targetURL
	return string(bodyBytes), nil
}

func (s *HumanSession) applyHumanHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("sec-ch-ua", `"Chromium";v="134", "Not:A-Brand";v="24", "Google Chrome";v="134"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"macOS"`)
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-fetch-user", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")

	if (s.client == nil || s.client.Jar == nil) && s.rawCookieHeader != "" {
		req.Header.Set("Cookie", s.rawCookieHeader)
	}

	if referer != "" {
		req.Header.Set("Referer", referer)
	} else if s.lastVisited != "" {
		req.Header.Set("Referer", s.lastVisited)
	}
}

// Dwell sleeps for a randomized log-normal duration between minSec and maxSec.
func (s *HumanSession) Dwell(minSec, maxSec float64) {
	if s.cfg.FastSleep {
		return
	}
	diff := maxSec - minSec
	if diff <= 0 {
		time.Sleep(time.Duration(minSec * float64(time.Second)))
		return
	}

	n, _ := rand.Int(rand.Reader, big.NewInt(1000))
	ratio := float64(n.Int64()) / 1000.0
	dwell := minSec + (diff * ratio)
	time.Sleep(time.Duration(dwell * float64(time.Second)))
}
