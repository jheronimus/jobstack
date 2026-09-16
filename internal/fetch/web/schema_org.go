package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	jsonLDScriptRegex = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	linkRegex         = regexp.MustCompile(`(?i)href=["']([^"']+)["']`)
)

type schemaJobPosting struct {
	Type        string `json:"@type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	DatePosted  string `json:"datePosted"`
	HiringOrg   struct {
		Name string `json:"name"`
	} `json:"hiringOrganization"`
	JobLocation struct {
		Address struct {
			Locality string `json:"addressLocality"`
			Region   string `json:"addressRegion"`
		} `json:"address"`
	} `json:"jobLocation"`
	BaseSalary struct {
		Value struct {
			Value    any    `json:"value"`
			MinValue any    `json:"minValue"`
			MaxValue any    `json:"maxValue"`
			Currency string `json:"currency"`
		} `json:"value"`
	} `json:"baseSalary"`
	EmploymentType string `json:"employmentType"`
}

// ScrapeSchemaOrg scrapes a single web page for Schema.org JobPosting LD+JSON.
func ScrapeSchemaOrg(ctx context.Context, client *http.Client, pageURL, fallbackCompany string) (*JobPosting, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, err
	}
	setBrowserHeaders(req)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}

	scripts := jsonLDScriptRegex.FindAllSubmatch(body, -1)
	for _, m := range scripts {
		if len(m) < 2 {
			continue
		}
		raw := strings.TrimSpace(string(m[1]))

		// Handle array of objects or single object
		var items []schemaJobPosting
		if strings.HasPrefix(raw, "[") {
			_ = json.Unmarshal([]byte(raw), &items)
		} else {
			var single schemaJobPosting
			if err := json.Unmarshal([]byte(raw), &single); err == nil {
				items = append(items, single)
			}
		}

		for _, item := range items {
			if item.Type != "JobPosting" || item.Title == "" {
				continue
			}

			company := fallbackCompany
			if item.HiringOrg.Name != "" {
				company = item.HiringOrg.Name
			}

			loc := item.JobLocation.Address.Locality
			if loc == "" {
				loc = item.JobLocation.Address.Region
			}

			h := sha256.Sum256([]byte(pageURL))
			id := fmt.Sprintf("web:ld:%s", hex.EncodeToString(h[:8]))

			pubDate := time.Now().UTC()
			if item.DatePosted != "" {
				if t, err := time.Parse(time.RFC3339, item.DatePosted); err == nil {
					pubDate = t
				} else if t, err := time.Parse("2006-01-02", item.DatePosted); err == nil {
					pubDate = t
				}
			}

			return &JobPosting{
				ID:          id,
				Company:     company,
				Title:       strings.TrimSpace(item.Title),
				URL:         pageURL,
				Description: CleanHTML(item.Description),
				Location:    loc,
				WorkMode:    item.EmploymentType,
				PublishedAt: pubDate,
			}, nil
		}
	}

	return nil, fmt.Errorf("no Schema.org JobPosting found on page")
}

// ScrapeCareerSite discovers job links on a career site hub and extracts JobPostings.
func ScrapeCareerSite(ctx context.Context, client *http.Client, siteID, companyName, hubURL string, maxLinks int) ([]*JobPosting, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hubURL, nil)
	if err != nil {
		return nil, err
	}
	setBrowserHeaders(req)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hub returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}

	// 1. Check if hub itself has Schema.org JobPostings
	scripts := jsonLDScriptRegex.FindAllSubmatch(body, -1)
	var directPostings []*JobPosting
	for _, m := range scripts {
		if len(m) < 2 {
			continue
		}
		var items []schemaJobPosting
		raw := strings.TrimSpace(string(m[1]))
		if strings.HasPrefix(raw, "[") {
			_ = json.Unmarshal([]byte(raw), &items)
		} else {
			var single schemaJobPosting
			if err := json.Unmarshal([]byte(raw), &single); err == nil {
				items = append(items, single)
			}
		}
		for _, item := range items {
			if item.Type == "JobPosting" && item.Title != "" {
				h := sha256.Sum256([]byte(fmt.Sprintf("%s:%s", hubURL, item.Title)))
				directPostings = append(directPostings, &JobPosting{
					ID:          fmt.Sprintf("web:%s:%s", siteID, hex.EncodeToString(h[:8])),
					SiteID:      siteID,
					Company:     companyName,
					Title:       strings.TrimSpace(item.Title),
					URL:         hubURL,
					Description: CleanHTML(item.Description),
					Location:    item.JobLocation.Address.Locality,
					WorkMode:    item.EmploymentType,
					PublishedAt: time.Now().UTC(),
				})
			}
		}
	}
	if len(directPostings) > 0 {
		return directPostings, nil
	}

	// 2. Discover vacancy links
	baseURL, err := url.Parse(hubURL)
	if err != nil {
		return nil, err
	}

	matches := linkRegex.FindAllStringSubmatch(string(body), -1)
	seen := make(map[string]bool)
	var targetURLs []string

	vacancyPatterns := []string{
		"/vacanc",
		"/job",
		"/career",
		"/position",
	}

	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		link := m[1]
		isVacancy := false
		for _, p := range vacancyPatterns {
			if strings.Contains(strings.ToLower(link), p) {
				isVacancy = true
				break
			}
		}
		if !isVacancy {
			continue
		}

		u, err := baseURL.Parse(link)
		if err != nil || u.Host != baseURL.Host {
			continue
		}
		full := u.String()
		if seen[full] || full == hubURL {
			continue
		}
		seen[full] = true
		targetURLs = append(targetURLs, full)
		if len(targetURLs) >= maxLinks {
			break
		}
	}

	// 3. Scrape up to maxLinks pages
	var postings []*JobPosting
	for _, target := range targetURLs {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		p, err := ScrapeSchemaOrg(subCtx, client, target, companyName)
		cancel()
		if err == nil && p != nil {
			p.SiteID = siteID
			postings = append(postings, p)
		}
	}

	return postings, nil
}

func setBrowserHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Sec-Ch-Ua", `"Chromium";v="124", "Google Chrome";v="124", "Not-A.Brand";v="99"`)
	req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
	req.Header.Set("Sec-Ch-Ua-Platform", `"macOS"`)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
}
