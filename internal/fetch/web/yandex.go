package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// YandexFetcher ingests vacancies from Yandex Jobs public API.
type YandexFetcher struct {
	client *http.Client
	apiURL string
}

// NewYandexFetcher creates a YandexFetcher.
func NewYandexFetcher(cfg Config) *YandexFetcher {
	apiURL := cfg.APIURL
	if apiURL == "" {
		apiURL = "https://yandex.ru/jobs/api/publications"
	}
	return &YandexFetcher{
		client: defaultClient(cfg),
		apiURL: apiURL,
	}
}

type yandexResponse struct {
	Publications []struct {
		ID           any    `json:"id"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Compensation string `json:"compensation,omitempty"`
		Cities       []struct {
			Name string `json:"name"`
		} `json:"cities,omitempty"`
		WorkFormats []struct {
			Name string `json:"name"`
		} `json:"work_formats,omitempty"`
	} `json:"publications"`
}

// Fetch pulls vacancies from Yandex jobs API.
func (f *YandexFetcher) Fetch(ctx context.Context) ([]*JobPosting, error) {
	reqURL := f.apiURL
	// Add search/filter params if querying root endpoint
	if strings.Contains(reqURL, "yandex.ru") && !strings.Contains(reqURL, "?") {
		q := url.Values{}
		q.Set("page_size", "50")
		reqURL = fmt.Sprintf("%s?%s", reqURL, q.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create yandex request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do yandex request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("yandex jobs api returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, fmt.Errorf("read yandex response: %w", err)
	}

	var data yandexResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("decode yandex response: %w", err)
	}

	var postings []*JobPosting
	for _, pub := range data.Publications {
		idStr := fmt.Sprintf("%v", pub.ID)
		if idStr == "" || pub.Title == "" {
			continue
		}

		location := ""
		if len(pub.Cities) > 0 {
			location = pub.Cities[0].Name
		}

		workMode := ""
		if len(pub.WorkFormats) > 0 {
			workMode = pub.WorkFormats[0].Name
		}

		cleanDesc := CleanHTML(pub.Description)
		pubURL := fmt.Sprintf("https://yandex.ru/jobs/vacancies/%s", idStr)

		postings = append(postings, &JobPosting{
			ID:          fmt.Sprintf("web:yandex:%s", idStr),
			SiteID:      "yandex",
			Company:     "Яндекс",
			Title:       strings.TrimSpace(pub.Title),
			URL:         pubURL,
			Description: cleanDesc,
			Location:    location,
			WorkMode:    workMode,
			Salary:      strings.TrimSpace(pub.Compensation),
			PublishedAt: time.Now().UTC(),
		})
	}

	return postings, nil
}
