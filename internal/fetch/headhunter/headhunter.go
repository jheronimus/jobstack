package headhunter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/store"
)

var (
	vacancyLinkRegex = regexp.MustCompile(`/vacancy/(\d+)`)
	jsonLDScriptRegex = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	htmlTagRegex      = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex   = regexp.MustCompile(`\s+`)
)

// JobPosting holds structured vacancy details extracted from HeadHunter JSON-LD schema.
type JobPosting struct {
	VacancyID      string    `json:"vacancy_id"`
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

// ExtractVacancyIDs parses search page HTML and returns ordered unique numeric vacancy IDs.
func ExtractVacancyIDs(pageHTML string) []string {
	var (
		ids  []string
		seen = make(map[string]bool)
	)

	matches := vacancyLinkRegex.FindAllStringSubmatch(pageHTML, -1)
	for _, m := range matches {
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

// ExtractJobPosting finds and parses the application/ld+json JobPosting payload from vacancy page HTML.
func ExtractJobPosting(vacancyID, pageHTML string) (*JobPosting, error) {
	scriptMatches := jsonLDScriptRegex.FindAllStringSubmatch(pageHTML, -1)
	for _, sm := range scriptMatches {
		if len(sm) < 2 {
			continue
		}

		rawJSON := strings.TrimSpace(sm[1])
		var schema jsonLDSchema
		if err := json.Unmarshal([]byte(rawJSON), &schema); err != nil {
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
				salMax = schema.BaseSalary.Value.Value
			}

			cleanDesc := CleanHTMLDescription(schema.Description)

			return &JobPosting{
				VacancyID:      vacancyID,
				Title:          strings.TrimSpace(schema.Title),
				Employer:       strings.TrimSpace(schema.HiringOrganization.Name),
				Description:    cleanDesc,
				Location:       strings.TrimSpace(schema.JobLocation.Address.AddressLocality),
				SalaryMin:      salMin,
				SalaryMax:      salMax,
				SalaryCurrency: strings.TrimSpace(schema.BaseSalary.Currency),
				PublishedAt:    pubTime,
				URL:            fmt.Sprintf("https://hh.ru/vacancy/%s", vacancyID),
			}, nil
		}
	}

	return nil, fmt.Errorf("no JobPosting JSON-LD found for vacancy %s", vacancyID)
}

// CleanHTMLDescription strips HTML tags and unescapes HTML entities for fingerprinting and clean display.
func CleanHTMLDescription(rawHTML string) string {
	noTags := htmlTagRegex.ReplaceAllString(rawHTML, " ")
	unescaped := html.UnescapeString(noTags)
	return strings.TrimSpace(whitespaceRegex.ReplaceAllString(unescaped, " "))
}

// ComputeFingerprint calculates SHA-256 hash of cleaned vacancy text for deduplication.
func ComputeFingerprint(title, employer, desc string) string {
	combined := strings.ToLower(strings.TrimSpace(title + "\n" + employer + "\n" + desc))
	h := sha256.Sum256([]byte(combined))
	return hex.EncodeToString(h[:])
}

// BuildRawAd converts a JobPosting into a store.RawAd.
func BuildRawAd(p *JobPosting, category string) (*store.RawAd, error) {
	payloadBytes, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal job posting payload: %w", err)
	}

	fp := ComputeFingerprint(p.Title, p.Employer, p.Description)

	return &store.RawAd{
		ID:          "hh:" + p.VacancyID,
		Fingerprint: fp,
		Source:      "headhunter",
		Category:    category,
		Payload:     string(payloadBytes),
		PublishedAt: p.PublishedAt,
	}, nil
}

// IngestVacancies converts a batch of JobPostings into RawAds and saves them into the database store.
func IngestVacancies(ctx context.Context, st *store.Store, postings []*JobPosting, category string) (int, error) {
	var rawAds []store.RawAd
	for _, p := range postings {
		ad, err := BuildRawAd(p, category)
		if err != nil {
			continue
		}
		rawAds = append(rawAds, *ad)
	}

	if len(rawAds) == 0 {
		return 0, nil
	}

	return st.SaveRawAds(ctx, rawAds)
}
