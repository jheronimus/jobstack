package fetch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/hh"
)

func TestParseQueries(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{"json array", `["product manager", "маркетолог"]`, []string{"product manager", "маркетолог"}},
		{"newlines", "product manager\nмаркетолог\n\nCPO", []string{"product manager", "маркетолог", "CPO"}},
		{"commas", "product manager, маркетолог", []string{"product manager", "маркетолог"}},
		{"empty", "", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseQueries(tt.raw); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseQueries(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestEnrichTelegramAds_HHInterception(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer func() { _ = st.Close() }()

	hhVacancyHTML := `
<!DOCTYPE html>
<html>
<head>
  <script type="application/ld+json">
  {
    "@context": "https://schema.org",
    "@type": "JobPosting",
    "title": "Senior Growth Product Manager",
    "description": "Drive user activation and retention.",
    "hiringOrganization": {
      "@type": "Organization",
      "name": "Acme Inc"
    },
    "jobLocation": {
      "@type": "Place",
      "address": {
        "@type": "PostalAddress",
        "addressLocality": "Remote"
      }
    },
    "baseSalary": {
      "@type": "MonetaryAmount",
      "currency": "USD",
      "value": {
        "@type": "QuantitativeValue",
        "minValue": 5000,
        "maxValue": 7000
      }
    },
    "datePosted": "2026-08-25T10:00:00Z"
  }
  </script>
</head>
</html>`

	hhServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vacancy/987654321" {
			_, _ = w.Write([]byte(hhVacancyHTML))
			return
		}
		http.NotFound(w, r)
	}))
	defer hhServer.Close()

	// 1. Ingest a raw Telegram ad containing an HH link
	tgAdText := "Ищем сильного Growth PM: https://hh.ru/vacancy/987654321?utm_source=telegram"
	payload, _ := json.Marshal(map[string]any{"text": tgAdText})

	_, err = st.SaveRawAds(ctx, []db.RawAd{{
		ID:          "tg:-100123456789:42",
		Fingerprint: "fp_tg_hh_intercept_1",
		Source:      "telegram",
		Category:    "product",
		Payload:     string(payload),
		PublishedAt: time.Now().UTC(),
	}})
	if err != nil {
		t.Fatalf("failed to save raw telegram ad: %v", err)
	}

	ingestor := New(st, Config{})
	hhClient := hh.NewWithBaseURL(hhServer.URL, "")

	enriched, err := ingestor.enrichTelegramAds(ctx, hhClient)
	if err != nil {
		t.Fatalf("enrichTelegramAds failed: %v", err)
	}
	if enriched != 1 {
		t.Fatalf("expected 1 enriched ad, got %d", enriched)
	}

	// 2. Verify the intercepted vacancy is stored as an HH raw ad
	hhAd, err := st.GetAdByHHID(ctx, "987654321")
	if err != nil || hhAd == nil {
		t.Fatalf("expected intercepted HH ad in store: %v", err)
	}
	if hhAd.TGID != "-100123456789:42" {
		t.Errorf("expected TGID '-100123456789:42', got %q", hhAd.TGID)
	}
	if hhAd.Source != "headhunter" {
		t.Errorf("expected source 'headhunter', got %q", hhAd.Source)
	}

	// 3. Verify original TG ad is marked processed
	origTGAd, err := st.GetRawAd(ctx, "tg:-100123456789:42")
	if err != nil || origTGAd == nil {
		t.Fatalf("expected original TG ad in store: %v", err)
	}
	if origTGAd.ProcessedAt == nil {
		t.Error("expected original TG ad to be marked processed")
	}
}
