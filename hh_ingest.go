package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultHHQueries = "product manager, product owner, продакт-менеджер, менеджер продукта, growth manager, head of content, директор по контенту, руководитель контент*, главный редактор, шеф-редактор, издатель, head of media, директор медиа*, руководитель медиа*, SMM Team Lead, head of SMM, руководитель SMM, lead SMM, руководитель (SMM OR СММ)"
)

var (
	vacancyLinkRegex     = regexp.MustCompile(`/(?:vacancy|applicant/vacancy)/(\d+)`)
	jsonLDScriptRegex    = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	htmlScriptStyleRegex = regexp.MustCompile(`(?is)<(?:script|style|svg|noscript)[^>]*>.*?</(?:script|style|svg|noscript)>`)
	brTagRegex           = regexp.MustCompile(`(?i)<br\s*/?>`)
	pCloseRegex          = regexp.MustCompile(`(?i)</p>`)
	liTagRegex           = regexp.MustCompile(`(?i)<li[^>]*>`)
	htmlTagRegex         = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex      = regexp.MustCompile(`[ \t\r\f\v]+`)
)

// HHVacancy represents a vacancy retrieved from HeadHunter web pages.
type HHVacancy struct {
	ID             string    `json:"id,omitempty"`
	VacancyID      string    `json:"vacancy_id,omitempty"`
	Title          string    `json:"title"`
	Employer       string    `json:"employer,omitempty"`
	Description    string    `json:"description"`
	Location       string    `json:"location,omitempty"`
	SalaryMin      int       `json:"salary_min,omitempty"`
	SalaryMax      int       `json:"salary_max,omitempty"`
	SalaryCurrency string    `json:"salary_currency,omitempty"`
	PublishedAt    time.Time `json:"published_at,omitempty"`
	URL            string    `json:"url,omitempty"`

	// Schema.org JSON-LD fields for direct unmarshaling from vacancy page script tags
	Type               string `json:"@type,omitempty"`
	DatePosted         string `json:"datePosted,omitempty"`
	HiringOrganization struct {
		Name string `json:"name"`
	} `json:"hiringOrganization,omitempty"`
	JobLocation struct {
		Address struct {
			AddressLocality string `json:"addressLocality"`
		} `json:"address"`
	} `json:"jobLocation,omitempty"`
	BaseSalary struct {
		Currency string `json:"currency"`
		Value    struct {
			MinValue int `json:"minValue"`
			MaxValue int `json:"maxValue"`
			Value    int `json:"value"`
		} `json:"value"`
	} `json:"baseSalary,omitempty"`
}

// Normalize populates canonical fields from parsed Schema.org data and strips HTML.
func (v *HHVacancy) Normalize(vacancyID string) {
	v.ID = vacancyID
	v.VacancyID = vacancyID
	v.Title = strings.TrimSpace(v.Title)
	if v.Employer == "" {
		v.Employer = strings.TrimSpace(v.HiringOrganization.Name)
	}
	if v.Location == "" {
		v.Location = strings.TrimSpace(v.JobLocation.Address.AddressLocality)
	}
	if v.SalaryMin == 0 && v.SalaryMax == 0 {
		v.SalaryMin = v.BaseSalary.Value.MinValue
		v.SalaryMax = v.BaseSalary.Value.MaxValue
		if v.SalaryMin == 0 && v.SalaryMax == 0 && v.BaseSalary.Value.Value > 0 {
			v.SalaryMin = v.BaseSalary.Value.Value
		}
	}
	if v.SalaryCurrency == "" {
		v.SalaryCurrency = v.BaseSalary.Currency
	}
	if v.PublishedAt.IsZero() && v.DatePosted != "" {
		if t, err := time.Parse(time.RFC3339, v.DatePosted); err == nil {
			v.PublishedAt = t.UTC()
		} else {
			v.PublishedAt = time.Now().UTC()
		}
	} else if v.PublishedAt.IsZero() {
		v.PublishedAt = time.Now().UTC()
	}
	if v.URL == "" {
		v.URL = fmt.Sprintf("https://hh.ru/vacancy/%s", vacancyID)
	}
	v.Description = CleanHTML(v.Description)

	// Clear Schema.org fields to keep persisted payload clean
	v.Type = ""
	v.DatePosted = ""
	v.HiringOrganization.Name = ""
	v.JobLocation.Address.AddressLocality = ""
	v.BaseSalary = struct {
		Currency string `json:"currency"`
		Value    struct {
			MinValue int `json:"minValue"`
			MaxValue int `json:"maxValue"`
			Value    int `json:"value"`
		} `json:"value"`
	}{}
}

// Search executes a vacancy search for a query and returns extracted jobs.
func (c *HHClient) Search(ctx context.Context, query string) ([]HHVacancy, error) {
	// Cap results per query to avoid triggering HeadHunter anti-bot / captcha protection
	// when fetching full vacancy details sequentially.
	const limit = 20

	var vacancyIDs []string
	seen := make(map[string]bool)

	for page := range 5 {
		if len(vacancyIDs) >= limit {
			break
		}

		if err := ctx.Err(); err != nil {
			return nil, err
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
			if errors.Is(err, ErrBotChallenge) {
				return nil, err
			}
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
		if err := ctx.Err(); err != nil {
			return vacancies, err
		}

		vac, err := c.Get(ctx, vid)
		if err != nil {
			if errors.Is(err, ErrBotChallenge) {
				return vacancies, err
			}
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

func extractJobPosting(vacancyID, pageHTML string) (*HHVacancy, error) {
	for _, sm := range jsonLDScriptRegex.FindAllStringSubmatch(pageHTML, -1) {
		if len(sm) < 2 {
			continue
		}
		var vac HHVacancy
		if err := json.Unmarshal([]byte(strings.TrimSpace(sm[1])), &vac); err != nil {
			continue
		}
		if vac.Type == "JobPosting" {
			vac.Normalize(vacancyID)
			return &vac, nil
		}
	}
	return nil, fmt.Errorf("no JobPosting schema found for vacancy %s", vacancyID)
}

// CleanHTML strips HTML tags, unescapes entities, and normalizes line breaks.
func CleanHTML(raw string) string {
	s := htmlScriptStyleRegex.ReplaceAllString(raw, " ")
	s = brTagRegex.ReplaceAllString(s, "\n")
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
func (e *HHEngine) Run(ctx context.Context) (int, error) {
	queriesSetting, _ := e.st.GetSetting(ctx, "hh_queries")
	queryList := ParseQueries(queriesSetting)
	if len(queryList) == 0 {
		queryList = ParseQueries(defaultHHQueries)
	}

	cookies, _ := e.st.GetSetting(ctx, "hh_cookies")
	client := NewHHClient(cookies)

	for _, query := range queryList {
		if ctx.Err() != nil {
			break
		}

		vacancies, err := client.Search(ctx, query)
		if err != nil {
			if errors.Is(err, ErrBotChallenge) {
				return 0, fmt.Errorf("headhunter query %q: %w", query, err)
			}
			slog.Warn("headhunter search query failed", "query", query, "error", err)
			continue
		}

		for _, v := range vacancies {
			if ctx.Err() != nil {
				break
			}
			if err := e.ingestVacancy(ctx, v, query); err != nil {
				slog.Warn("ingest headhunter vacancy failed", "id", v.ID, "error", err)
			}
		}
	}

	return e.ProcessPending(ctx)
}

func (e *HHEngine) ingestVacancy(ctx context.Context, v HHVacancy, query string) error {
	adID := "hh:" + v.ID

	existingAd, _ := e.st.GetRawAd(ctx, adID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		_ = e.st.PurgeAd(ctx, adID)
	}

	payloadBytes, err := json.Marshal(v)
	if err != nil {
		return err
	}
	rawAd := RawAd{
		ID:          adID,
		Source:      "headhunter",
		HHID:        v.ID,
		Category:    query,
		Payload:     string(payloadBytes),
		PublishedAt: v.PublishedAt,
	}
	_, err = e.st.SaveRawAds(ctx, []RawAd{rawAd})
	return err
}

func (e *HHEngine) processVacancy(ctx context.Context, v HHVacancy, query string) (int, error) {
	adID := "hh:" + v.ID
	if err := e.ingestVacancy(ctx, v, query); err != nil {
		return 0, fmt.Errorf("ingest vacancy: %w", err)
	}

	if handled, _ := e.st.HandleDuplicate(ctx, adID, v.URL, v.Title, v.Employer, 14); handled {
		return 0, nil
	}

	salary := formatSalary(v.SalaryMin, v.SalaryMax, v.SalaryCurrency)
	body := v.Description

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

	if err := EvaluateJob(ctx, e.st, &job); err != nil {
		return 0, fmt.Errorf("evaluate job: %w", err)
	}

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

// ProcessPending drains and processes all pending HeadHunter raw ads.
func (e *HHEngine) ProcessPending(ctx context.Context) (int, error) {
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
		if v.ID == "" {
			if v.VacancyID != "" {
				v.ID = v.VacancyID
			} else {
				v.ID = strings.TrimPrefix(ad.ID, "hh:")
			}
		}
		slog.Info("processing hh vacancy", "index", idx+1, "total", len(ads), "id", v.ID, "title", v.Title)
		n, err := e.processVacancy(ctx, v, ad.Category)
		if err != nil {
			slog.Warn("process hh vacancy failed", "ad_id", ad.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}

// ReprocessBetween re-evaluates all raw HeadHunter ads published between since and until.
func (e *HHEngine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	if err := e.st.ResetRawAdsBetween(ctx, since, until, "headhunter"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}
	return e.ProcessPending(ctx)
}

// ReprocessPending processes all pending raw HeadHunter ads without resetting already processed ones.
func (e *HHEngine) ReprocessPending(ctx context.Context) (int, error) {
	return e.ProcessPending(ctx)
}
