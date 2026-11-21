package main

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
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultHHBaseURL = "https://hh.ru"
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
	defaultHHQueries = "product manager, product owner, продакт-менеджер, менеджер продукта, growth manager, head of content, директор по контенту, руководитель контент*, главный редактор, шеф-редактор, издатель, head of media, директор медиа*, руководитель медиа*, SMM Team Lead, head of SMM, руководитель SMM, lead SMM, руководитель (SMM OR СММ OR SММ)"
)

var (
	ErrSessionExpired = errors.New("session expired or unauthenticated")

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

// HHVacancy represents a vacancy retrieved from HeadHunter web pages.
type HHVacancy struct {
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
	Discovered  int
	Actionable  int
	Raised      int
	NextTouchIn time.Duration
	Message     string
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

	c.httpClient = &http.Client{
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

// Auth verifies whether the configured cookies represent an active, authenticated session.
func (c *HHClient) Auth(ctx context.Context) error {
	if strings.TrimSpace(c.Cookies) == "" {
		return errors.New("cookies are empty")
	}

	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		if errors.Is(err, ErrSessionExpired) {
			return ErrSessionExpired
		}
		return fmt.Errorf("connect to HeadHunter: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") ||
		strings.Contains(htmlContent, "action=\"/account/login\"") ||
		strings.Contains(htmlContent, "data-qa=\"account-captcha-form\"") {
		return ErrSessionExpired
	}

	return nil
}

// Search executes a vacancy search for a query and returns extracted jobs.
func (c *HHClient) Search(ctx context.Context, query string, limit int) ([]HHVacancy, error) {
	if limit <= 0 {
		limit = 20
	}

	var vacancyIDs []string
	seen := make(map[string]bool)

	for page := range 5 {
		if len(vacancyIDs) >= limit {
			break
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		qText := query
		searchField := "name"
		if strings.HasPrefix(strings.ToLower(qText), "all:") {
			qText = strings.TrimSpace(qText[4:])
			searchField = ""
		} else if strings.HasPrefix(strings.ToLower(qText), "name:") {
			qText = strings.TrimSpace(qText[5:])
			searchField = "name"
		} else if strings.Contains(qText, "NAME:") || strings.Contains(qText, "DESCRIPTION:") || strings.Contains(qText, "COMPANY_NAME:") {
			searchField = ""
		}

		params := url.Values{}
		params.Set("text", qText)
		if searchField != "" {
			params.Set("search_field", searchField)
		}
		params.Set("order_by", "publication_time")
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

	var vacancies []HHVacancy
	for _, vid := range vacancyIDs {
		select {
		case <-ctx.Done():
			return vacancies, ctx.Err()
		default:
		}

		vac, err := c.Get(ctx, vid)
		if err != nil {
			continue
		}
		vacancies = append(vacancies, *vac)
		c.dwell(0.5, 1.5)
	}

	return vacancies, nil
}

// Get fetches and parses a single vacancy by its ID.
func (c *HHClient) Get(ctx context.Context, vacancyID string) (*HHVacancy, error) {
	detailURL := fmt.Sprintf("/vacancy/%s", vacancyID)
	detailHTML, err := c.doGet(ctx, detailURL, "")
	if err != nil {
		return nil, fmt.Errorf("fetch vacancy %s: %w", vacancyID, err)
	}

	return extractJobPosting(vacancyID, detailHTML)
}

type hhResumeState struct {
	Attributes struct {
		Hash               string `json:"hash"`
		Title              string `json:"title"`
		CanTouch           bool   `json:"canTouch"`
		CanPublishOrUpdate bool   `json:"canPublishOrUpdate"`
		NextTouchAt        int64  `json:"nextTouchAt"`
	} `json:"_attributes"`
}

func extractApplicantResumes(unescaped string) []hhResumeState {
	idx := strings.Index(unescaped, `"applicantResumes":`)
	if idx == -1 {
		return nil
	}
	start := idx + len(`"applicantResumes":`)
	for start < len(unescaped) && (unescaped[start] == ' ' || unescaped[start] == '\t' || unescaped[start] == '\n' || unescaped[start] == '\r') {
		start++
	}
	if start >= len(unescaped) || unescaped[start] != '[' {
		return nil
	}

	depth := 0
	inString := false
	escaped := false
	end := -1
	for i := start; i < len(unescaped); i++ {
		ch := unescaped[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				end = i + 1
				break
			}
		}
	}
	if end == -1 {
		return nil
	}

	var resumes []hhResumeState
	if err := json.Unmarshal([]byte(unescaped[start:end]), &resumes); err != nil {
		return nil
	}
	return resumes
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		return "сейчас"
	}
	hours := int(d.Hours())
	mins := int(d.Minutes()) % 60
	if hours > 0 {
		return fmt.Sprintf("%d ч %d мин", hours, mins)
	}
	if mins <= 0 {
		return "1 мин"
	}
	return fmt.Sprintf("%d мин", mins)
}

// RaiseCVs finds all actionable CVs and raises them in search.
func (c *HHClient) RaiseCVs(ctx context.Context) (*RaiseResult, error) {
	if strings.TrimSpace(c.Cookies) == "" {
		return nil, errors.New("cookies not configured")
	}

	c.dwell(1.0, 2.0)
	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") || strings.Contains(htmlContent, "action=\"/account/login\"") {
		return nil, ErrSessionExpired
	}

	unescaped := html.UnescapeString(htmlContent)
	structuredResumes := extractApplicantResumes(unescaped)

	var actionableIDs []string
	var discovered int
	var minNextTouchAt int64

	if len(structuredResumes) > 0 {
		discovered = len(structuredResumes)
		for _, r := range structuredResumes {
			if r.Attributes.CanTouch && r.Attributes.Hash != "" {
				actionableIDs = append(actionableIDs, r.Attributes.Hash)
			} else if r.Attributes.NextTouchAt > 0 {
				if minNextTouchAt == 0 || r.Attributes.NextTouchAt < minNextTouchAt {
					minNextTouchAt = r.Attributes.NextTouchAt
				}
			}
		}
	} else {
		blocks := resumeBlockRe.FindAllString(htmlContent, -1)
		discovered = len(blocks)
		if discovered == 0 {
			ids := resumeIDRe.FindAllStringSubmatch(htmlContent, -1)
			discovered = len(ids)
		}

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

	var nextTouchIn time.Duration
	var msg string

	if actionable > 0 {
		msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия %d, успешно поднято %d.", discovered, actionable, raised)
	} else if minNextTouchAt > 0 {
		nextTouchIn = time.Until(time.UnixMilli(minNextTouchAt))
		if nextTouchIn > 0 {
			msg = fmt.Sprintf("Обнаружено %d резюме, все активны. Ближайшее поднятие через %s.", discovered, formatDuration(nextTouchIn))
		} else {
			msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия 0.", discovered)
		}
	} else {
		msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия 0.", discovered)
	}

	return &RaiseResult{
		Discovered:  discovered,
		Actionable:  actionable,
		Raised:      raised,
		NextTouchIn: nextTouchIn,
		Message:     msg,
	}, nil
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

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return "", ErrSessionExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d for %q", resp.StatusCode, targetURL)
	}

	if resp.Request != nil && resp.Request.URL != nil {
		c.effectiveBaseURL = resp.Request.URL.Scheme + "://" + resp.Request.URL.Host
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(b), nil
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

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		return "", ErrSessionExpired
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(b), nil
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

func extractJobPosting(vacancyID, pageHTML string) (*HHVacancy, error) {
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

			cleanDesc := CleanHTML(schema.Description)

			return &HHVacancy{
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

// CleanHTML strips HTML tags, unescapes entities, and normalizes line breaks.
func CleanHTML(raw string) string {
	s := brTagRegex.ReplaceAllString(raw, "\n")
	s = pCloseRegex.ReplaceAllString(s, "\n\n")
	s = liTagRegex.ReplaceAllString(s, "\n• ")
	s = htmlTagRegex.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)

	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		trimmed := strings.TrimSpace(whitespaceRegex.ReplaceAllString(line, " "))
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

// --- HeadHunter Pipeline Engine ---

// HHEngine orchestrates HH search -> normalization -> evaluation -> persistence.
type HHEngine struct {
	st *Store
}

// NewHHEngine creates a new HeadHunter processing engine.
func NewHHEngine(st *Store) *HHEngine {
	return &HHEngine{st: st}
}

// Run executes the search, normalization, deduplication, and evaluation cycle for configured queries.
func (e *HHEngine) Run(ctx context.Context, limitPerQuery int) (int, error) {
	if limitPerQuery <= 0 {
		limitPerQuery = 20
	}

	queriesSetting, _ := e.st.GetSetting(ctx, "hh_queries")
	queryList := ParseQueries(queriesSetting)
	if len(queryList) == 0 {
		queryList = ParseQueries(defaultHHQueries)
	}

	client := NewHHClient("")
	savedCount := 0

	for _, query := range queryList {
		if ctx.Err() != nil {
			return savedCount, ctx.Err()
		}

		vacancies, err := client.Search(ctx, query, limitPerQuery)
		if err != nil {
			slog.Warn("headhunter search query failed", "query", query, "error", err)
			continue
		}

		for _, v := range vacancies {
			if ctx.Err() != nil {
				return savedCount, ctx.Err()
			}

			n, err := e.processVacancy(ctx, v, query)
			if err != nil {
				slog.Warn("process headhunter vacancy failed", "id", v.ID, "error", err)
				continue
			}
			savedCount += n
		}
	}

	return savedCount, nil
}

func (e *HHEngine) processVacancy(ctx context.Context, v HHVacancy, query string) (int, error) {
	adID := "hh:" + v.ID

	existingAd, _ := e.st.GetRawAd(ctx, adID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return 0, nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		_ = e.st.PurgeAd(ctx, adID)
	}

	payloadBytes, _ := json.Marshal(v)
	rawAd := RawAd{
		ID:          adID,
		Source:      "headhunter",
		HHID:        v.ID,
		Category:    query,
		Payload:     string(payloadBytes),
		PublishedAt: v.PublishedAt,
	}
	if _, err := e.st.SaveRawAds(ctx, []RawAd{rawAd}); err != nil {
		return 0, fmt.Errorf("save raw ad: %w", err)
	}

	dup, _ := e.st.FindDuplicateJob(ctx, v.Title, v.Employer, 14)
	if dup != nil {
		_ = e.st.AttachDuplicateURL(ctx, dup.AdsID, v.URL)
		_ = e.st.MarkAdProcessed(ctx, adID)
		return 0, nil
	}

	salary := formatSalary(v.SalaryMin, v.SalaryMax, v.SalaryCurrency)
	body := CleanHTML(v.Description)

	workMode := ""
	extracted, err := ExtractJob(ctx, e.st, body, v.Title, v.Employer)
	if err == nil && extracted != nil {
		if strings.TrimSpace(extracted.Summary) != "" {
			body = extracted.Summary
		}
		workMode = extracted.WorkMode
	}

	job := Job{
		AdsID:    adID,
		Title:    v.Title,
		Employer: v.Employer,
		Location: v.Location,
		WorkMode: workMode,
		Salary:   salary,
		Body:     body,
		HHID:     v.ID,
		Source:   "headhunter",
	}

	eval, err := EvaluateJob(ctx, e.st, job)
	if err != nil {
		return 0, fmt.Errorf("evaluate job: %w", err)
	}
	if eval == nil {
		_ = e.st.MarkAdProcessed(ctx, adID)
		return 0, nil
	}

	job.Country = eval.Country
	job.Town = eval.Town
	job.WorkMode = eval.WorkMode
	job.IsTargetRole = eval.IsTargetRole
	job.IsEngineering = eval.IsEngineering
	job.IsEntryLevel = eval.IsEntryLevel
	job.IsEligible = eval.IsEligible
	job.FitReason = eval.FitReason
	job.EvaluatedAt = &eval.EvaluatedAt

	if err := e.st.SaveJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save job: %w", err)
	}

	_ = e.st.MarkAdProcessed(ctx, adID)
	if job.IsEligible {
		return 1, nil
	}
	return 0, nil
}

// ParseQueries parses query configuration from JSON array or comma-delimited strings.
func ParseQueries(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var jsonList []string
	if err := json.Unmarshal([]byte(raw), &jsonList); err == nil {
		var res []string
		for _, q := range jsonList {
			q = strings.TrimSpace(q)
			if q != "" {
				res = append(res, q)
			}
		}
		if len(res) > 0 {
			return res
		}
	}

	var res []string
	for q := range strings.SplitSeq(raw, ",") {
		q = strings.Trim(strings.TrimSpace(q), `"'[]`)
		if q != "" {
			res = append(res, q)
		}
	}
	return res
}

func formatSalary(min, max int, currency string) string {
	if min == 0 && max == 0 {
		return ""
	}
	curr := currency
	if curr == "" || curr == "RUR" {
		curr = "₽"
	}
	if min > 0 && max > 0 {
		return fmt.Sprintf("%d – %d %s", min, max, curr)
	}
	if min > 0 {
		return fmt.Sprintf("от %d %s", min, curr)
	}
	return fmt.Sprintf("до %d %s", max, curr)
}

// ReprocessBetween re-evaluates all raw HeadHunter ads published between since and until.
func (e *HHEngine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	ads, err := e.st.GetRawAdsBetween(ctx, since, until, "headhunter")
	if err != nil {
		return 0, fmt.Errorf("get raw ads between: %w", err)
	}
	if len(ads) == 0 {
		return 0, nil
	}

	if err := e.st.ResetRawAdsBetween(ctx, since, until, "headhunter"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}

	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		var v HHVacancy
		if err := json.Unmarshal([]byte(ad.Payload), &v); err != nil {
			slog.Warn("unmarshal raw hh ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		slog.Info("reprocessing hh vacancy", "index", idx+1, "total", len(ads), "id", v.ID, "title", v.Title)
		n, err := e.processVacancy(ctx, v, ad.Category)
		if err != nil {
			slog.Warn("reprocess hh vacancy failed", "ad_id", ad.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}

// ReprocessPending processes all pending raw HeadHunter ads without resetting already processed ones.
func (e *HHEngine) ReprocessPending(ctx context.Context) (int, error) {
	ads, err := e.st.GetPendingRawAds(ctx, 1000)
	if err != nil {
		return 0, fmt.Errorf("get pending raw ads: %w", err)
	}
	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		if ad.Source != "headhunter" {
			continue
		}
		var v HHVacancy
		if err := json.Unmarshal([]byte(ad.Payload), &v); err != nil {
			slog.Warn("unmarshal raw hh ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		slog.Info("processing pending hh vacancy", "index", idx+1, "total", len(ads), "id", v.ID, "title", v.Title)
		n, err := e.processVacancy(ctx, v, ad.Category)
		if err != nil {
			slog.Warn("process pending hh vacancy failed", "ad_id", ad.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}
