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

	"jobstack/internal/db"
)

var (
	vacancyLinkRegex       = regexp.MustCompile(`/(?:vacancy|applicant/vacancy)/(\d+)`)
	hhURLRegex             = regexp.MustCompile(`(?i)(?:https?://)?(?:[a-z0-9-]+\.)?(?:hh\.ru|hh\.kz|rabota\.by|hh\.uz)/(?:[^/\s"'>)]+/)*(?:vacancy|applicant/vacancy)/(\d+)`)
	jsonLDScriptRegex      = regexp.MustCompile(`(?is)<script[^>]+type=["']application/ld\+json["'][^>]*>(.*?)</script>`)
	htmlTagRegex           = regexp.MustCompile(`<[^>]*>`)
	whitespaceRegex        = regexp.MustCompile(`\s+`)
)

// NormalizeURL strips tracking queries (UTM tags, hhtmFrom, etc.) and returns canonical URL https://hh.ru/vacancy/{id}.
func NormalizeURL(rawURL string) (canonicalURL string, vacancyID string, ok bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", false
	}

	matches := hhURLRegex.FindStringSubmatch(trimmed)
	if len(matches) >= 2 {
		vid := matches[1]
		return fmt.Sprintf("https://hh.ru/vacancy/%s", vid), vid, true
	}
	return "", "", false
}

// ExtractHHVacancyLinks searches text for any HeadHunter vacancy URLs and returns unique canonical URLs.
func ExtractHHVacancyLinks(text string) []string {
	var results []string
	seen := make(map[string]bool)

	allLinks := hhURLRegex.FindAllStringSubmatch(text, -1)
	for _, m := range allLinks {
		if len(m) >= 2 {
			vid := m[1]
			if !seen[vid] {
				seen[vid] = true
				results = append(results, fmt.Sprintf("https://hh.ru/vacancy/%s", vid))
			}
		}
	}
	return results
}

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

// BuildRawAd converts a JobPosting into a db.RawAd.
func BuildRawAd(p *JobPosting, category string) (*db.RawAd, error) {
	payloadBytes, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal job posting payload: %w", err)
	}

	fp := ComputeFingerprint(p.Title, p.Employer, p.Description)

	return &db.RawAd{
		ID:          "hh:" + p.VacancyID,
		Fingerprint: fp,
		Source:      "headhunter",
		HHID:        p.VacancyID,
		Category:    category,
		Payload:     string(payloadBytes),
		PublishedAt: p.PublishedAt,
	}, nil
}

// IngestVacancies converts a batch of JobPostings into RawAds and saves them into the database db.
func IngestVacancies(ctx context.Context, st *db.Store, postings []*JobPosting, category string) (int, error) {
	var rawAds []db.RawAd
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

var (
	dutySectionRegex   = regexp.MustCompile(`(?is)(?:обязанност|задач|предстоит|делать|ждем|ожидаем|требован)[^:\n]{0,30}:\s*(.+)`)
	cutoffSectionRegex = regexp.MustCompile(`(?is)(?:услови|предлагаем|мы предлагаем|плюшки|бонусы|о компании)[^:\n]{0,30}:.*`)
	splitBulletRegex   = regexp.MustCompile(`[\n;•·]+|(?:^|\s)[-–—]\s+`)
	stripBulletPrefix  = regexp.MustCompile(`^[-–—\s•·\*\d\.)]+`)
	fluffBulletRegex   = regexp.MustCompile(`(?i)^(?:график|оформление|дмс|печеньки|мы|наш|офис|локация)`)
	htmlBreakRegex     = regexp.MustCompile(`(?i)<(?:li|p|br|div)[^>]*>`)
)

// ExtractBulletPoints parses duties and requirements into concise bullet points (<= 500 chars).
func ExtractBulletPoints(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}

	// 1. Convert HTML list items and paragraphs to clean newlines with bullet dashes
	cleaned := htmlBreakRegex.ReplaceAllString(raw, "\n- ")
	cleaned = htmlTagRegex.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)

	// 2. Locate duties/requirements section if present
	targetText := cleaned
	if sm := dutySectionRegex.FindStringSubmatch(cleaned); len(sm) >= 2 {
		targetText = sm[1]
	}

	// 3. Cut off conditions/offers/company boilerplate
	targetText = cutoffSectionRegex.ReplaceAllString(targetText, "")

	// 4. Split by bullets, newlines, semicolons
	rawLines := splitBulletRegex.Split(targetText, -1)

	var bullets []string
	totalLen := 0
	const maxChars = 500
	const maxBullets = 6

	for _, line := range rawLines {
		line = stripBulletPrefix.ReplaceAllString(line, "")
		line = strings.TrimSpace(whitespaceRegex.ReplaceAllString(line, " "))
		runes := []rune(line)
		if len(runes) < 15 || len(runes) > 200 {
			continue
		}
		if fluffBulletRegex.MatchString(line) {
			continue
		}
		bLine := "- " + line
		lineRunes := len([]rune(bLine))
		if totalLen+lineRunes+1 > maxChars || len(bullets) >= maxBullets {
			break
		}
		bullets = append(bullets, bLine)
		totalLen += lineRunes + 1
	}

	if len(bullets) == 0 {
		// Fallback: take clean chunk up to 400 chars
		plain := strings.TrimSpace(whitespaceRegex.ReplaceAllString(CleanHTMLDescription(raw), " "))
		runes := []rune(plain)
		if len(runes) > 400 {
			plain = string(runes[:400]) + "..."
		}
		if plain != "" {
			return "- " + plain
		}
		return ""
	}

	return strings.Join(bullets, "\n")
}

// JobPostingToJob converts a structured JobPosting into a normalized db.Job with concise bullets.
func JobPostingToJob(p *JobPosting) db.Job {
	salStr := ""
	if p.SalaryMin > 0 || p.SalaryMax > 0 {
		currency := p.SalaryCurrency
		if currency == "" {
			currency = "₽"
		}
		switch strings.ToUpper(currency) {
		case "RUR", "RUB":
			currency = "₽"
		case "USD":
			currency = "$"
		case "EUR":
			currency = "€"
		}
		if p.SalaryMin > 0 && p.SalaryMax > 0 {
			salStr = fmt.Sprintf("%d – %d %s", p.SalaryMin, p.SalaryMax, currency)
		} else if p.SalaryMin > 0 {
			salStr = fmt.Sprintf("от %d %s", p.SalaryMin, currency)
		} else if p.SalaryMax > 0 {
			salStr = fmt.Sprintf("до %d %s", p.SalaryMax, currency)
		}
	}

	body := ExtractBulletPoints(p.Description)
	if body == "" {
		body = p.Description
	}

	return db.Job{
		AdsID:    "hh:" + p.VacancyID,
		Title:    p.Title,
		Employer: p.Employer,
		Location: p.Location,
		WorkMode: "",
		Salary:   salStr,
		Body:     body,
		HHID:     p.VacancyID,
		Source:   "headhunter",
	}
}
