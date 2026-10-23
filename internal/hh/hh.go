package hh

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultBaseURL   = "https://hh.ru"
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

var (
	resumeBlockRe     = regexp.MustCompile(`(?s)<div[^>]*data-qa="resume"[^>]*>.*?</div>`)
	resumeIDRe        = regexp.MustCompile(`data-qa-id="([^"]+)"`)
	actionableBtnRe   = regexp.MustCompile(`data-qa="resume-update-button"|Поднять в поиске`)
	vacancyLinkRegex  = regexp.MustCompile(`/(?:vacancy|applicant/vacancy)/(\d+)`)
	jsonLDScriptRegex = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	brTagRegex        = regexp.MustCompile(`(?i)<br\s*/?>`)
	pCloseRegex       = regexp.MustCompile(`(?i)</p>`)
	liTagRegex        = regexp.MustCompile(`(?i)<li[^>]*>`)
	htmlTagRegex      = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex   = regexp.MustCompile(`[ \t\r\f\v]+`)
)

// Job represents a vacancy retrieved from HeadHunter.
type Job struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Employer       string    `json:"employer"`
	Description    string    `json:"description"`
	Location       string    `json:"location,omitempty"`
	SalaryMin      int       `json:"salary_min,omitempty"`
	SalaryMax      int       `json:"salary_max,omitempty"`
	SalaryCurrency string    `json:"salary_currency,omitempty"`
	PublishedAt    time.Time `json:"published_at"`
	URL            string    `json:"url"`
}

// RaiseResult reports the outcome of raising resumes on HeadHunter.
type RaiseResult struct {
	Discovered int
	Actionable int
	Raised     int
	Message    string
}

// Client interacts directly with HeadHunter's web endpoints.
type Client struct {
	BaseURL   string
	Cookies   string
	FastSleep bool

	httpClient *http.Client
	xsrfToken  string
}

// New creates a new HeadHunter client configured with the provided cookies.
func New(cookies string) *Client {
	return NewWithBaseURL(defaultBaseURL, cookies)
}

// NewWithBaseURL creates a HeadHunter client pointing to a custom URL (useful for testing).
func NewWithBaseURL(baseURL, cookies string) *Client {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	c := &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Cookies: cookies,
	}
	c.initHTTPClient()
	return c
}

func (c *Client) initHTTPClient() {
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(c.BaseURL)

	c.httpClient = &http.Client{
		Jar:     jar,
		Timeout: 20 * time.Second,
	}

	if c.Cookies == "" {
		return
	}

	// 1. Try JSON cookies
	var cookieList []struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Domain string `json:"domain"`
		Path   string `json:"path"`
	}
	if strings.HasPrefix(strings.TrimSpace(c.Cookies), "[") {
		if err := json.Unmarshal([]byte(c.Cookies), &cookieList); err == nil {
			for _, item := range cookieList {
				path := item.Path
				if path == "" {
					path = "/"
				}
				domain := strings.TrimPrefix(item.Domain, ".")
				if domain == "" && u != nil && net.ParseIP(u.Hostname()) == nil && u.Hostname() != "localhost" {
					domain = u.Hostname()
				}
				hc := &http.Cookie{
					Name:   item.Name,
					Value:  item.Value,
					Path:   path,
					Domain: domain,
				}
				if u != nil {
					targetURL := u
					if domain != "" && !strings.EqualFold(domain, u.Hostname()) {
						targetURL = &url.URL{Scheme: "https", Host: domain, Path: "/"}
					}
					c.httpClient.Jar.SetCookies(targetURL, []*http.Cookie{hc})
				}
				if item.Name == "_xsrf" {
					c.xsrfToken = item.Value
				}
			}
			return
		}
	}

	// 2. Standard key=value; pairs
	var httpCookies []*http.Cookie
	for _, p := range strings.Split(c.Cookies, ";") {
		p = strings.TrimSpace(p)
		if idx := strings.Index(p, "="); idx > 0 {
			k := strings.TrimSpace(p[:idx])
			v := strings.TrimSpace(p[idx+1:])
			httpCookies = append(httpCookies, &http.Cookie{
				Name:  k,
				Value: v,
				Path:  "/",
			})
			if k == "_xsrf" {
				c.xsrfToken = v
			}
		}
	}
	if u != nil {
		c.httpClient.Jar.SetCookies(u, httpCookies)
	}
}

// Auth verifies whether the configured cookies represent an active, authenticated session.
func (c *Client) Auth(ctx context.Context) error {
	if strings.TrimSpace(c.Cookies) == "" {
		return errors.New("cookies are empty")
	}

	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return fmt.Errorf("connect to HeadHunter: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") ||
		strings.Contains(htmlContent, "action=\"/account/login\"") ||
		strings.Contains(htmlContent, "data-qa=\"account-captcha-form\"") {
		return errors.New("session expired or unauthenticated")
	}

	return nil
}

// Search executes a vacancy search for a query and returns extracted jobs.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 20
	}

	var vacancyIDs []string
	seen := make(map[string]bool)

	for page := 0; page < 5; page++ {
		if len(vacancyIDs) >= limit {
			break
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		params := url.Values{}
		params.Set("text", query)
		params.Set("search_field", "name")
		params.Set("area", "113")
		params.Set("page", fmt.Sprintf("%d", page))

		searchURL := fmt.Sprintf("/search/vacancy?%s", params.Encode())
		searchHTML, err := c.doGet(ctx, searchURL, "")
		if err != nil {
			slog.Warn("failed to fetch HH search page", "query", query, "page", page, "error", err)
			break
		}

		ids := extractVacancyIDs(searchHTML)
		if len(ids) == 0 {
			break
		}

		for _, id := range ids {
			if !seen[id] && len(vacancyIDs) < limit {
				seen[id] = true
				vacancyIDs = append(vacancyIDs, id)
			}
		}

		c.dwell(0.5, 1.5)
	}

	var jobs []Job
	for _, vid := range vacancyIDs {
		select {
		case <-ctx.Done():
			return jobs, ctx.Err()
		default:
		}

		job, err := c.Get(ctx, vid)
		if err != nil {
			continue
		}
		jobs = append(jobs, *job)
		c.dwell(0.5, 1.5)
	}

	return jobs, nil
}

// Get fetches and parses a single vacancy by its ID.
func (c *Client) Get(ctx context.Context, vacancyID string) (*Job, error) {
	detailURL := fmt.Sprintf("/vacancy/%s", vacancyID)
	detailHTML, err := c.doGet(ctx, detailURL, "")
	if err != nil {
		return nil, fmt.Errorf("fetch vacancy %s: %w", vacancyID, err)
	}

	return extractJobPosting(vacancyID, detailHTML)
}

// RaiseCVs finds all actionable CVs and raises them in search.
func (c *Client) RaiseCVs(ctx context.Context) (*RaiseResult, error) {
	if strings.TrimSpace(c.Cookies) == "" {
		return nil, errors.New("cookies not configured")
	}

	c.dwell(1.0, 2.0)
	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") || strings.Contains(htmlContent, "action=\"/account/login\"") {
		return nil, errors.New("session expired or unauthenticated")
	}

	blocks := resumeBlockRe.FindAllString(htmlContent, -1)
	discovered := len(blocks)
	if discovered == 0 {
		ids := resumeIDRe.FindAllStringSubmatch(htmlContent, -1)
		discovered = len(ids)
	}

	var actionableIDs []string
	for _, block := range blocks {
		if actionableBtnRe.MatchString(block) {
			if idMatch := resumeIDRe.FindStringSubmatch(block); len(idMatch) > 1 {
				actionableIDs = append(actionableIDs, idMatch[1])
			}
		}
	}

	if len(actionableIDs) == 0 && actionableBtnRe.MatchString(htmlContent) {
		for _, idMatch := range resumeIDRe.FindAllStringSubmatch(htmlContent, -1) {
			if len(idMatch) > 1 {
				actionableIDs = append(actionableIDs, idMatch[1])
			}
		}
	}

	actionable := len(actionableIDs)
	raised := 0

	for _, resumeID := range actionableIDs {
		c.dwell(1.5, 3.5)
		slog.Info("attempting to raise resume on HeadHunter", "resume_id", resumeID)

		form := url.Values{"resume": {resumeID}}
		postURL := fmt.Sprintf("/applicant/resumes/touch?resume=%s", resumeID)
		_, err := c.doPost(ctx, postURL, "/applicant/my_resumes", form)
		if err != nil {
			slog.Warn("raise request notice", "resume_id", resumeID, "error", err)
			continue
		}
		raised++
		c.dwell(2.0, 4.0)
	}

	msg := fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия %d, успешно поднято %d.", discovered, actionable, raised)
	return &RaiseResult{
		Discovered: discovered,
		Actionable: actionable,
		Raised:     raised,
		Message:    msg,
	}, nil
}

// Internal HTTP helpers

func (c *Client) doGet(ctx context.Context, pathOrURL string, referer string) (string, error) {
	targetURL := pathOrURL
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		targetURL = c.BaseURL + "/" + strings.TrimPrefix(pathOrURL, "/")
	}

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

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d for %q", resp.StatusCode, targetURL)
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (c *Client) doPost(ctx context.Context, pathOrURL string, referer string, form url.Values) (string, error) {
	targetURL := pathOrURL
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		targetURL = c.BaseURL + "/" + strings.TrimPrefix(pathOrURL, "/")
	}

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
	return string(b), nil
}

func (c *Client) applyHeaders(req *http.Request, referer string) {
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("sec-ch-ua", `"Chromium";v="134", "Not:A-Brand";v="24", "Google Chrome";v="134"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"macOS"`)
	req.Header.Set("sec-fetch-dest", "document")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-site", "same-origin")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
}

func (c *Client) dwell(minSec, maxSec float64) {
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

// Extraction helpers

func extractVacancyIDs(pageHTML string) []string {
	var ids []string
	seen := make(map[string]bool)
	for _, m := range vacancyLinkRegex.FindAllStringSubmatch(pageHTML, -1) {
		if len(m) >= 2 {
			id := m[1]
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

type jsonLDSchema struct {
	Type               string `json:"@type"`
	Title              string `json:"title"`
	Description        string `json:"description"`
	DatePosted         string `json:"datePosted"`
	HiringOrganization struct {
		Name string `json:"name"`
	} `json:"hiringOrganization"`
	JobLocation struct {
		Address struct {
			AddressLocality string `json:"addressLocality"`
		} `json:"address"`
	} `json:"jobLocation"`
	BaseSalary struct {
		Currency string `json:"currency"`
		Value    struct {
			MinValue int `json:"minValue"`
			MaxValue int `json:"maxValue"`
			Value    int `json:"value"`
		} `json:"value"`
	} `json:"baseSalary"`
}

func extractJobPosting(vacancyID, pageHTML string) (*Job, error) {
	for _, sm := range jsonLDScriptRegex.FindAllStringSubmatch(pageHTML, -1) {
		if len(sm) < 2 {
			continue
		}
		var schema jsonLDSchema
		if err := json.Unmarshal([]byte(strings.TrimSpace(sm[1])), &schema); err != nil {
			continue
		}
		if schema.Type == "JobPosting" {
			pubTime := time.Now().UTC()
			if schema.DatePosted != "" {
				if t, err := time.Parse(time.RFC3339, schema.DatePosted); err == nil {
					pubTime = t.UTC()
				}
			}
			salMin := schema.BaseSalary.Value.MinValue
			salMax := schema.BaseSalary.Value.MaxValue
			if salMin == 0 && salMax == 0 && schema.BaseSalary.Value.Value > 0 {
				salMin = schema.BaseSalary.Value.Value
			}

			cleanDesc := html.UnescapeString(htmlTagRegex.ReplaceAllString(schema.Description, " "))
			cleanDesc = strings.TrimSpace(whitespaceRegex.ReplaceAllString(cleanDesc, " "))

			return &Job{
				ID:             vacancyID,
				Title:          strings.TrimSpace(schema.Title),
				Employer:       strings.TrimSpace(schema.HiringOrganization.Name),
				Description:    cleanDesc,
				Location:       strings.TrimSpace(schema.JobLocation.Address.AddressLocality),
				SalaryMin:      salMin,
				SalaryMax:      salMax,
				SalaryCurrency: schema.BaseSalary.Currency,
				PublishedAt:    pubTime,
				URL:            fmt.Sprintf("https://hh.ru/vacancy/%s", vacancyID),
			}, nil
		}
	}
	return nil, fmt.Errorf("no JobPosting schema found for vacancy %s", vacancyID)
}

// CleanHTML strips HTML tags, unescapes entities, and normalizes line breaks and whitespace.
func CleanHTML(raw string) string {
	s := brTagRegex.ReplaceAllString(raw, "\n")
	s = pCloseRegex.ReplaceAllString(s, "\n\n")
	s = liTagRegex.ReplaceAllString(s, "\n• ")
	s = htmlTagRegex.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)

	var lines []string
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(whitespaceRegex.ReplaceAllString(line, " "))
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

