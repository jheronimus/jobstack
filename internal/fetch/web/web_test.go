package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobstack/internal/fetch/web"
)

func TestDetectEndpoint_JSON_LD(t *testing.T) {
	htmlContent := `<!DOCTYPE html>
<html>
<head>
    <script type="application/ld+json">
    {
        "@context": "https://schema.org",
        "@type": "JobPosting",
        "title": "Senior Product Manager",
        "description": "Develop B2C platforms",
        "hiringOrganization": {
            "@type": "Organization",
            "name": "Acme Corp"
        }
    }
    </script>
</head>
<body><h1>Careers</h1></body>
</html>`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(htmlContent))
	}))
	defer ts.Close()

	ctx := context.Background()
	probe, err := web.DetectEndpoint(ctx, ts.URL)
	if err != nil {
		t.Fatalf("DetectEndpoint failed: %v", err)
	}

	if probe.ParserType != "schema_ld" {
		t.Errorf("expected parser type 'schema_ld', got %q", probe.ParserType)
	}
	if probe.HasAPI {
		t.Errorf("expected HasAPI to be false for schema_ld")
	}
}

func TestDetectEndpoint_DirectAPI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/vacancies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"title":"Product Lead","description":"Manage roadmap"}]`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body>Welcome</body></html>`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx := context.Background()
	probe, err := web.DetectEndpoint(ctx, ts.URL)
	if err != nil {
		t.Fatalf("DetectEndpoint failed: %v", err)
	}

	if probe.ParserType != "json_api" {
		t.Errorf("expected parser type 'json_api', got %q", probe.ParserType)
	}
	if !probe.HasAPI {
		t.Errorf("expected HasAPI to be true")
	}
	if probe.APIURL == "" {
		t.Errorf("expected non-empty APIURL")
	}
}

func TestYandexFetcher_Fetch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"publications": [
				{
					"id": "12345",
					"title": "Product Manager Рекомендаций",
					"description": "<p>Управление развитием рекомендаций</p>",
					"cities": [{"name": "Москва"}],
					"compensation": "200 000 руб."
				}
			]
		}`))
	}))
	defer ts.Close()

	ctx := context.Background()
	fetcher := web.NewYandexFetcher(web.Config{APIURL: ts.URL})
	jobs, err := fetcher.Fetch(ctx)
	if err != nil {
		t.Fatalf("Yandex fetch failed: %v", err)
	}

	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if jobs[0].Company != "Яндекс" {
		t.Errorf("expected company 'Яндекс', got %q", jobs[0].Company)
	}
	if jobs[0].Title != "Product Manager Рекомендаций" {
		t.Errorf("expected title 'Product Manager Рекомендаций', got %q", jobs[0].Title)
	}
	if jobs[0].Location != "Москва" {
		t.Errorf("expected location 'Москва', got %q", jobs[0].Location)
	}
}

func TestVKFetcher_Fetch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html>
		<html>
		<head>
		<script id="__NEXT_DATA__" type="application/json">
		{
			"props": {
				"pageProps": {
					"initialVacancies": [
						{
							"id": 5555,
							"title": "Senior Product Manager",
							"work_format": "Гибридный",
							"remote": true,
							"prof_area": {"name": "Управление продуктом"},
							"group": {"name": "VK Видео"},
							"specialty": {"name": "Управление IT продуктом"},
							"town": {"name": "Москва"},
							"tags": [{"name": "product management"}, {"name": "mobile"}]
						}
					]
				}
			}
		}
		</script>
		</head>
		</html>`))
	}))
	defer ts.Close()

	ctx := context.Background()
	fetcher := web.NewVKFetcher(web.Config{APIURL: ts.URL})
	jobs, err := fetcher.Fetch(ctx)
	if err != nil {
		t.Fatalf("VK fetch failed: %v", err)
	}

	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if jobs[0].Company != "VK (VK Видео)" {
		t.Errorf("expected company 'VK (VK Видео)', got %q", jobs[0].Company)
	}
	if jobs[0].Title != "Senior Product Manager" {
		t.Errorf("expected title 'Senior Product Manager', got %q", jobs[0].Title)
	}
	if !strings.Contains(jobs[0].Description, "product management") {
		t.Errorf("expected tags in description, got %q", jobs[0].Description)
	}
}

func TestScrapeSchemaOrg(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html>
		<html>
		<head>
		<script type="application/ld+json">
		{
			"@context": "https://schema.org/",
			"@type": "JobPosting",
			"title": "Head of Marketing",
			"description": "<p>Управление маркетингом и воронками</p>",
			"datePosted": "2026-03-01",
			"hiringOrganization": {
				"@type": "Organization",
				"name": "Авито"
			},
			"jobLocation": {
				"@type": "Place",
				"address": {
					"@type": "PostalAddress",
					"addressLocality": "Москва"
				}
			}
		}
		</script>
		</head>
		</html>`))
	}))
	defer ts.Close()

	ctx := context.Background()
	job, err := web.ScrapeSchemaOrg(ctx, http.DefaultClient, ts.URL, "Авито")
	if err != nil {
		t.Fatalf("ScrapeSchemaOrg failed: %v", err)
	}

	if job.Title != "Head of Marketing" {
		t.Errorf("expected title 'Head of Marketing', got %q", job.Title)
	}
	if job.Company != "Авито" {
		t.Errorf("expected company 'Авито', got %q", job.Company)
	}
	if job.Location != "Москва" {
		t.Errorf("expected location 'Москва', got %q", job.Location)
	}
}

