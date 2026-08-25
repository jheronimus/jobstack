package headhunter

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"jobstack/internal/db"
)

const (
	defaultBaseURL   = "https://hh.ru"
	defaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36"
	defaultArea      = "113"
)

// Fetcher handles HTTP retrieval of HeadHunter search pages and vacancy details.
type Fetcher struct {
	client    *http.Client
	baseURL   string
	userAgent string
	area      string
	delay     time.Duration
}

// Config defines options for the HeadHunter fetcher.
type Config struct {
	BaseURL   string
	UserAgent string
	Area      string
	Timeout   time.Duration
	Delay     time.Duration
}

// NewFetcher creates a new HeadHunter fetcher client.
func NewFetcher(cfg Config) *Fetcher {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = defaultUserAgent
	}
	area := cfg.Area
	if area == "" {
		area = defaultArea
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	delay := cfg.Delay
	if delay == 0 {
		delay = 1 * time.Second
	}

	return &Fetcher{
		client: &http.Client{
			Timeout: timeout,
		},
		baseURL:   baseURL,
		userAgent: ua,
		area:      area,
		delay:     delay,
	}
}

// FetchSearchQuery executes paginated search for a query and saves new vacancies into the database.
func (f *Fetcher) FetchSearchQuery(ctx context.Context, st *db.Store, query string, limit int) (int, error) {
	if limit <= 0 {
		limit = 20
	}

	var vacancyIDs []string
	seen := make(map[string]bool)

	// Collect vacancy IDs from up to 5 pages
	for page := 0; page < 5; page++ {
		if len(vacancyIDs) >= limit {
			break
		}

		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		default:
		}

		params := url.Values{}
		params.Set("text", query)
		params.Set("search_field", "name")
		params.Set("area", f.area)
		params.Set("page", fmt.Sprintf("%d", page))

		searchURL := fmt.Sprintf("%s/search/vacancy?%s", f.baseURL, params.Encode())
		searchHTML, err := f.getHTML(ctx, searchURL)
		if err != nil {
			slog.Warn("failed to fetch HH search page", "query", query, "page", page, "error", err)
			break
		}

		ids := ExtractVacancyIDs(searchHTML)
		if len(ids) == 0 {
			break
		}

		for _, id := range ids {
			if !seen[id] && len(vacancyIDs) < limit {
				seen[id] = true
				vacancyIDs = append(vacancyIDs, id)
			}
		}

		time.Sleep(f.delay)
	}

	totalSaved := 0
	for _, vid := range vacancyIDs {
		select {
		case <-ctx.Done():
			return totalSaved, ctx.Err()
		default:
		}

		// Fast check if vacancy already stored
		existing, _ := st.GetRawAd(ctx, "hh:"+vid)
		if existing != nil {
			continue
		}

		detailURL := fmt.Sprintf("%s/vacancy/%s", f.baseURL, vid)
		detailHTML, err := f.getHTML(ctx, detailURL)
		if err != nil {
			slog.Warn("failed to fetch HH vacancy detail page", "vacancy_id", vid, "error", err)
			continue
		}

		posting, err := ExtractJobPosting(vid, detailHTML)
		if err != nil {
			continue
		}

		saved, err := IngestVacancies(ctx, st, []*JobPosting{posting}, query)
		if err == nil {
			totalSaved += saved
		}

		time.Sleep(f.delay)
	}

	return totalSaved, nil
}

// FetchVacancy fetches and parses a single HeadHunter vacancy by its ID, verifying HTTP 200 OK.
func (f *Fetcher) FetchVacancy(ctx context.Context, vid string) (*JobPosting, error) {
	canonicalURL := fmt.Sprintf("%s/vacancy/%s", f.baseURL, vid)
	detailHTML, err := f.getHTML(ctx, canonicalURL)
	if err != nil {
		return nil, fmt.Errorf("fetch vacancy %s: %w", vid, err)
	}

	posting, err := ExtractJobPosting(vid, detailHTML)
	if err != nil {
		return nil, fmt.Errorf("extract job posting for %s: %w", vid, err)
	}
	return posting, nil
}

// FetchAllQueries fetches vacancies for multiple queries.
func (f *Fetcher) FetchAllQueries(ctx context.Context, st *db.Store, queries []string, limitPerQuery int) (int, error) {
	total := 0
	for _, q := range queries {
		slog.Info("fetching HeadHunter query", "query", q)
		saved, err := f.FetchSearchQuery(ctx, st, q, limitPerQuery)
		if err != nil {
			slog.Warn("query fetch failed", "query", q, "error", err)
			continue
		}
		slog.Info("completed HeadHunter query", "query", q, "new_vacancies", saved)
		total += saved
	}
	return total, nil
}

func (f *Fetcher) getHTML(ctx context.Context, reqURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")

	resp, err := f.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("do request %q: %w", reqURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d for %q", resp.StatusCode, reqURL)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response body: %w", err)
	}

	return string(bodyBytes), nil
}
