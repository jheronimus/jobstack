package web

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/db"
)

var (
	jsonLDPattern = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	htmlTagRegex  = regexp.MustCompile(`<[^>]*>`)
	spaceRegex    = regexp.MustCompile(`\s+`)
)

// JobPosting represents a normalized job extracted from a company website.
type JobPosting struct {
	ID          string    `json:"id"`
	SiteID      string    `json:"site_id"`
	Company     string    `json:"company"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Description string    `json:"description"`
	Location    string    `json:"location,omitempty"`
	WorkMode    string    `json:"work_mode,omitempty"`
	Salary      string    `json:"salary,omitempty"`
	PublishedAt time.Time `json:"published_at"`
}

// Config holds client options for fetching company websites.
type Config struct {
	APIURL     string
	HTTPClient *http.Client
}

func defaultClient(cfg Config) *http.Client {
	if cfg.HTTPClient != nil {
		return cfg.HTTPClient
	}
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Timeout: 20 * time.Second,
		Jar:     jar,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
}

// ProbeResult represents endpoint detection findings for a career site.
type ProbeResult struct {
	URL        string `json:"url"`
	HasAPI     bool   `json:"has_api"`
	APIURL     string `json:"api_url,omitempty"`
	ParserType string `json:"parser_type"` // "json_api", "schema_ld", "html"
}

// DetectEndpoint inspects a career URL to check if an open JSON API or Schema.org LD+JSON is available.
func DetectEndpoint(ctx context.Context, siteURL string) (*ProbeResult, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, siteURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("probe site: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1MB limit
	if err != nil {
		return nil, fmt.Errorf("read probe response: %w", err)
	}
	bodyStr := string(bodyBytes)

	// 1. Check for Schema.org JobPosting LD+JSON
	if strings.Contains(bodyStr, "application/ld+json") && strings.Contains(bodyStr, "JobPosting") {
		return &ProbeResult{
			URL:        siteURL,
			HasAPI:     false,
			ParserType: "schema_ld",
		}, nil
	}

	// 2. Check for standard REST API endpoints on host
	parsed, err := url.Parse(siteURL)
	if err == nil && parsed.Scheme != "" && parsed.Host != "" {
		candidatePaths := []string{
			"/api/vacancies",
			"/api/jobs",
			"/api/v1/vacancies",
		}
		for _, p := range candidatePaths {
			testURL := fmt.Sprintf("%s://%s%s", parsed.Scheme, parsed.Host, p)
			apiReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, testURL, nil)
			if apiReq != nil {
				apiReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
				apiReq.Header.Set("Accept", "application/json")
				apiResp, err := client.Do(apiReq)
				if err == nil {
					ct := apiResp.Header.Get("Content-Type")
					if strings.Contains(ct, "application/json") && apiResp.StatusCode == http.StatusOK {
						_ = apiResp.Body.Close()
						return &ProbeResult{
							URL:        siteURL,
							HasAPI:     true,
							APIURL:     testURL,
							ParserType: "json_api",
						}, nil
					}
					_ = apiResp.Body.Close()
				}
			}
		}
	}

	// 3. Fallback to regular HTML
	return &ProbeResult{
		URL:        siteURL,
		HasAPI:     false,
		ParserType: "html",
	}, nil
}

// CleanHTML removes HTML markup and extra whitespace from rich text descriptions.
func CleanHTML(raw string) string {
	stripped := htmlTagRegex.ReplaceAllString(raw, " ")
	return strings.TrimSpace(spaceRegex.ReplaceAllString(stripped, " "))
}

// BuildRawAd converts a Web JobPosting into a db.RawAd ready for storage in the ads table.
func BuildRawAd(p *JobPosting) (*db.RawAd, error) {
	payloadBytes, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal web job posting: %w", err)
	}

	rawText := fmt.Sprintf("%s\n%s\n%s", p.Title, p.Company, p.Description)
	hash := sha256.Sum256([]byte(rawText))
	fingerprint := hex.EncodeToString(hash[:])

	pubAt := p.PublishedAt
	if pubAt.IsZero() {
		pubAt = time.Now().UTC()
	}

	return &db.RawAd{
		ID:          p.ID,
		Fingerprint: fingerprint,
		Source:      "web",
		Category:    p.SiteID,
		Payload:     string(payloadBytes),
		PublishedAt: pubAt,
	}, nil
}
