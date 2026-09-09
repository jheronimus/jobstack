package headhunter_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/browse"
	"jobstack/internal/db"
	"jobstack/internal/fetch/headhunter"
)

const sampleSearchHTML = `
<!DOCTYPE html>
<html>
<body>
  <div class="vacancy-card">
    <a href="/vacancy/11223344?from=suggest_post&hhtmFrom=vacancy_search_list">Senior Product Manager</a>
    <a href="https://hh.ru/vacancy/11223344?query=test">Duplicate Link</a>
  </div>
  <div class="vacancy-card">
    <a href="/vacancy/55667788">Marketing Director</a>
  </div>
  <div class="footer">
    <a href="/employer/12345">Company Link</a>
  </div>
</body>
</html>
`

const sampleVacancyHTML = `
<!DOCTYPE html>
<html>
<head>
  <script type="application/ld+json">
  {
    "@context": "https://schema.org",
    "@type": "JobPosting",
    "title": "Lead Product Manager",
    "description": "<p>We are looking for a Lead PM to drive our core digital platform.</p><ul><li>5+ years PM experience</li><li>Strong analytics skills</li></ul>",
    "hiringOrganization": {
      "@type": "Organization",
      "name": "Fintech Solutions"
    },
    "jobLocation": {
      "@type": "Place",
      "address": {
        "@type": "PostalAddress",
        "addressLocality": "Москва"
      }
    },
    "baseSalary": {
      "@type": "MonetaryAmount",
      "currency": "RUR",
      "value": {
        "@type": "QuantitativeValue",
        "minValue": 300000,
        "maxValue": 450000
      }
    },
    "datePosted": "2026-08-20T12:00:00+03:00"
  }
  </script>
</head>
<body>
  <h1>Lead Product Manager</h1>
</body>
</html>
`

func TestExtractVacancyIDsFromSearchHTML(t *testing.T) {
	ids := headhunter.ExtractVacancyIDs(sampleSearchHTML)

	if len(ids) != 2 {
		t.Fatalf("expected 2 unique vacancy IDs, got %d: %v", len(ids), ids)
	}

	if ids[0] != "11223344" || ids[1] != "55667788" {
		t.Errorf("unexpected extracted IDs: %v", ids)
	}
}

func TestParseJobPostingJSONLD(t *testing.T) {
	posting, err := headhunter.ExtractJobPosting("11223344", sampleVacancyHTML)
	if err != nil {
		t.Fatalf("ExtractJobPosting failed: %v", err)
	}

	if posting == nil {
		t.Fatal("expected non-nil JobPosting")
	}

	if posting.VacancyID != "11223344" {
		t.Errorf("expected VacancyID '11223344', got %q", posting.VacancyID)
	}

	if posting.Title != "Lead Product Manager" {
		t.Errorf("expected Title 'Lead Product Manager', got %q", posting.Title)
	}

	if posting.Employer != "Fintech Solutions" {
		t.Errorf("expected Employer 'Fintech Solutions', got %q", posting.Employer)
	}

	if posting.Location != "Москва" {
		t.Errorf("expected Location 'Москва', got %q", posting.Location)
	}

	if posting.SalaryMin != 300000 || posting.SalaryMax != 450000 || posting.SalaryCurrency != "RUR" {
		t.Errorf("unexpected salary: min=%d max=%d curr=%s", posting.SalaryMin, posting.SalaryMax, posting.SalaryCurrency)
	}

	if !strings.Contains(posting.Description, "Lead PM to drive our core digital platform") {
		t.Errorf("unexpected description: %q", posting.Description)
	}
}

func TestBuildRawAdFromHHVacancy(t *testing.T) {
	posting := &headhunter.JobPosting{
		VacancyID:      "998877",
		Title:          "Senior Marketing Specialist",
		Employer:       "Growth Agency",
		Description:    "Plan and execute multichannel growth marketing campaigns.",
		Location:       "Remote",
		SalaryMin:      200000,
		SalaryMax:      250000,
		SalaryCurrency: "RUR",
		PublishedAt:    time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC),
	}

	rawAd, err := headhunter.BuildRawAd(posting, "Marketing Growth")
	if err != nil {
		t.Fatalf("BuildRawAd failed: %v", err)
	}

	if rawAd.ID != "hh:998877" {
		t.Errorf("expected ID 'hh:998877', got %q", rawAd.ID)
	}

	if rawAd.Source != "headhunter" {
		t.Errorf("expected Source 'headhunter', got %q", rawAd.Source)
	}

	if rawAd.Category != "Marketing Growth" {
		t.Errorf("expected Category 'Marketing Growth', got %q", rawAd.Category)
	}

	if rawAd.Fingerprint == "" {
		t.Error("expected non-empty Fingerprint")
	}

	if !strings.Contains(rawAd.Payload, "Senior Marketing Specialist") {
		t.Errorf("expected Payload to contain title, got: %s", rawAd.Payload)
	}
}

func TestIngestHHVacanciesToStore(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	postings := []*headhunter.JobPosting{
		{
			VacancyID:   "101",
			Title:       "Product Manager",
			Employer:    "TechCorp",
			Description: "Manage roadmap",
			PublishedAt: time.Now().UTC(),
		},
		{
			VacancyID:   "102",
			Title:       "Scrum Master",
			Employer:    "AgileCorp",
			Description: "Facilitate sprints",
			PublishedAt: time.Now().UTC(),
		},
	}

	saved, err := headhunter.IngestVacancies(ctx, st, postings, "Product Management")
	if err != nil {
		t.Fatalf("IngestVacancies failed: %v", err)
	}

	if saved != 2 {
		t.Errorf("expected 2 saved vacancies, got %d", saved)
	}

	// Test duplicate insertion
	savedAgain, err := headhunter.IngestVacancies(ctx, st, postings, "Product Management")
	if err != nil {
		t.Fatalf("duplicate IngestVacancies failed: %v", err)
	}
	if savedAgain != 0 {
		t.Errorf("expected 0 saved on duplicate ingest, got %d", savedAgain)
	}

	// Verify retrieved from store
	ad, err := st.GetRawAd(ctx, "hh:101")
	if err != nil {
		t.Fatalf("failed to get raw ad hh:101: %v", err)
	}
	if ad == nil || ad.Category != "Product Management" {
		t.Errorf("unexpected retrieved ad: %+v", ad)
	}
}

func TestNormalizeURL(t *testing.T) {
	testCases := []struct {
		name         string
		input        string
		wantURL      string
		wantID       string
		wantOK       bool
	}{
		{
			name:    "full URL with heavy UTM parameters",
			input:   "https://hh.ru/vacancy/127917382?utm_medium=cpc_hh&utm_source=clickmehhru&utm_campaign=1309997&utm_local_campaign=1811977&utm_content=1359604",
			wantURL: "https://hh.ru/vacancy/127917382",
			wantID:  "127917382",
			wantOK:  true,
		},
		{
			name:    "regional subdomain spb.hh.ru",
			input:   "http://spb.hh.ru/vacancy/11223344",
			wantURL: "https://hh.ru/vacancy/11223344",
			wantID:  "11223344",
			wantOK:  true,
		},
		{
			name:    "mobile applicant path",
			input:   "https://m.hh.ru/applicant/vacancy/99887766?hhtmFrom=search",
			wantURL: "https://hh.ru/vacancy/99887766",
			wantID:  "99887766",
			wantOK:  true,
		},
		{
			name:    "hh.kz domain",
			input:   "https://hh.kz/vacancy/55443322",
			wantURL: "https://hh.ru/vacancy/55443322",
			wantID:  "55443322",
			wantOK:  true,
		},
		{
			name:    "non hh url",
			input:   "https://example.com/jobs/123",
			wantURL: "",
			wantID:  "",
			wantOK:  false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotURL, gotID, ok := headhunter.NormalizeURL(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("expected ok=%v, got %v", tc.wantOK, ok)
			}
			if gotURL != tc.wantURL {
				t.Errorf("expected URL %q, got %q", tc.wantURL, gotURL)
			}
			if gotID != tc.wantID {
				t.Errorf("expected ID %q, got %q", tc.wantID, gotID)
			}
		})
	}
}

func TestExtractHHVacancyLinks(t *testing.T) {
	text := `Привет! Ищем сильного продакта. Подробнее тут:
https://hh.ru/vacancy/12345678?utm_source=tg_channel
И еще вакансия маркетолога:
https://spb.hh.ru/vacancy/87654321
И дубль: https://hh.ru/vacancy/12345678`

	links := headhunter.ExtractHHVacancyLinks(text)
	if len(links) != 2 {
		t.Fatalf("expected 2 unique canonical links, got %d: %v", len(links), links)
	}

	if links[0] != "https://hh.ru/vacancy/12345678" || links[1] != "https://hh.ru/vacancy/87654321" {
		t.Errorf("unexpected extracted links: %v", links)
	}
}

func TestFetchVacancy(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vacancy/777" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(sampleVacancyHTML))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	fetcher := headhunter.NewFetcher(headhunter.Config{
		BaseURL: ts.URL,
	})

	posting, err := fetcher.FetchVacancy(context.Background(), "777")
	if err != nil {
		t.Fatalf("FetchVacancy failed: %v", err)
	}

	if posting.VacancyID != "777" {
		t.Errorf("expected VacancyID '777', got %q", posting.VacancyID)
	}
	if posting.Title != "Lead Product Manager" {
		t.Errorf("expected Title 'Lead Product Manager', got %q", posting.Title)
	}

	job := headhunter.JobPostingToJob(posting)
	if job.AdsID != "hh:777" {
		t.Errorf("expected AdsID 'hh:777', got %q", job.AdsID)
	}
	if job.HHID != "777" {
		t.Errorf("expected HHID '777', got %q", job.HHID)
	}
	if job.PrimaryURL() != "https://hh.ru/vacancy/777" {
		t.Errorf("expected PrimaryURL 'https://hh.ru/vacancy/777', got %q", job.PrimaryURL())
	}
}

func TestSearchVacancies(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/vacancy") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(sampleSearchHTML))
			return
		}
		if r.URL.Path == "/vacancy/11223344" || r.URL.Path == "/vacancy/55667788" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(sampleVacancyHTML))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	sess := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   ts.URL,
		Cookies:   "hhtoken=test-token",
		FastSleep: true,
	})

	fetcher := headhunter.NewFetcher(headhunter.Config{
		BaseURL: ts.URL,
		Session: sess,
	})

	postings, err := fetcher.SearchVacancies(context.Background(), "product manager", 10)
	if err != nil {
		t.Fatalf("SearchVacancies failed: %v", err)
	}

	if len(postings) != 2 {
		t.Fatalf("expected 2 postings, got %d", len(postings))
	}
	if postings[0].VacancyID != "11223344" {
		t.Errorf("expected VacancyID 11223344, got %q", postings[0].VacancyID)
	}
}

func TestExtractBulletPoints(t *testing.T) {
	html := `
	<div>
		<p>О компании: Мы классная компания лидеров.</p>
		<p>Обязанности:</p>
		<ul>
			<li>Разработка и реализация контентной стратегии</li>
			<li>Управление распределенной редакцией и авторами</li>
			<li>Анализ продуктовых метрик и конверсии</li>
		</ul>
		<p>Мы предлагаем: ДМС, печеньки, офис в центре.</p>
	</div>
	`
	bullets := headhunter.ExtractBulletPoints(html)
	if !strings.Contains(bullets, "- Разработка и реализация контентной стратегии") {
		t.Errorf("expected duties bullet, got:\n%s", bullets)
	}
	if !strings.Contains(bullets, "- Управление распределенной редакцией и авторами") {
		t.Errorf("expected editorial bullet, got:\n%s", bullets)
	}
	if strings.Contains(bullets, "ДМС") {
		t.Errorf("expected perks stripped out, but found DMS:\n%s", bullets)
	}
	if len([]rune(bullets)) > 500 {
		t.Errorf("expected bullets <= 500 chars, got %d", len([]rune(bullets)))
	}
}


