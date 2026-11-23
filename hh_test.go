package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHH_CleanHTML(t *testing.T) {
	raw := `<p>Привет, мир!<br>Мы ищем разработчика.</p><ul><li>Опыт от 3 лет</li></ul>`
	got := CleanHTML(raw)
	if !strings.Contains(got, "Привет, мир!") {
		t.Errorf("expected clean paragraph, got: %s", got)
	}
	if !strings.Contains(got, "Опыт от 3 лет") {
		t.Errorf("expected clean bullet list, got: %s", got)
	}
}

func TestHH_ParseQueries(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{`["product manager", "маркетолог"]`, 2},
		{`product manager, маркетолог, lead`, 3},
		{"", 0},
	}
	for _, tc := range cases {
		got := ParseQueries(tc.input)
		if len(got) != tc.want {
			t.Errorf("ParseQueries(%q) = %d items, want %d", tc.input, len(got), tc.want)
		}
	}
}

func TestHH_ClientAuthAndSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "my_resumes") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"applicantResumes":[{"_attributes":{"hash":"res1","title":"Product Manager","canTouch":true}}]}`))
			return
		}
		if strings.Contains(r.URL.Path, "search/vacancy") {
			if r.URL.Query().Get("order_by") != "publication_time" {
				t.Errorf("expected order_by=publication_time, got %q", r.URL.Query().Get("order_by"))
			}
			if r.URL.Query().Get("text") == "all_test" && r.URL.Query().Get("search_field") != "" {
				t.Errorf("expected empty search_field for all: prefix, got %q", r.URL.Query().Get("search_field"))
			} else if r.URL.Query().Get("text") == "product" && r.URL.Query().Get("search_field") != "name" {
				t.Errorf("expected search_field=name for default search, got %q", r.URL.Query().Get("search_field"))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<a href="/vacancy/12345">Vacancy 1</a>`))
			return
		}
		if strings.Contains(r.URL.Path, "vacancy/12345") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`
				<script type="application/ld+json">
				{
					"@type": "JobPosting",
					"title": "Senior Product Manager",
					"description": "Lead product",
					"hiringOrganization": {"name": "Yandex"},
					"jobLocation": {"address": {"addressLocality": "Москва"}}
				}
				</script>
			`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx := context.Background()
	client := NewHHClientWithBaseURL(srv.URL, "session=valid;_xsrf=token")
	client.FastSleep = true

	if err := client.Auth(ctx); err != nil {
		t.Fatalf("client.Auth failed: %v", err)
	}

	ids, err := client.SearchIDs(ctx, "product", 20)
	if err != nil {
		t.Fatalf("client.SearchIDs failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != "12345" {
		t.Fatalf("unexpected search results: %+v", ids)
	}
	vac, err := client.Get(ctx, ids[0])
	if err != nil {
		t.Fatalf("client.Get failed: %v", err)
	}
	if vac.ID != "12345" {
		t.Fatalf("unexpected vacancy ID: %s", vac.ID)
	}

	if _, err := client.SearchIDs(ctx, "all:all_test", 20); err != nil {
		t.Fatalf("client.SearchIDs with all: failed: %v", err)
	}
}

func TestHHEngine_ReprocessPending(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	eng := &HHEngine{st: st, SkipFetch: true}
	n, err := eng.Run(ctx)
	if err != nil {
		t.Fatalf("HHEngine.Run failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}
}

func TestHHEngine_ProcessPendingDebt(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	rawAd := RawAd{
		ID:          "hh:98765",
		Source:      "headhunter",
		HHID:        "98765",
		Payload:     `{"id":"98765","title":"Product Manager","employer":"Acme","url":"https://hh.ru/vacancy/98765","description":"<p>Job text</p>"}`,
		PublishedAt: time.Now().UTC(),
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{rawAd}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	eng := &HHEngine{st: st, SkipFetch: true}
	n, err := eng.Run(ctx)
	if err != nil {
		t.Fatalf("HHEngine.Run failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}

	since := time.Now().UTC().Add(-1 * time.Hour)
	until := time.Now().UTC().Add(1 * time.Hour)
	if err := st.ResetRawAdsBetween(ctx, since, until, "headhunter"); err != nil {
		t.Fatalf("ResetRawAdsBetween failed: %v", err)
	}
	n2, err := eng.Run(ctx)
	if err != nil {
		t.Fatalf("HHEngine.Run after reset failed: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("expected 0, got %d", n2)
	}
}

func TestHH_BotChallengeDetection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Подтвердите, что вы не робот</title></head><body><h1>Подтвердите, что вы не робот</h1><form action="/account/captcha"></form></body></html>`))
	}))
	defer srv.Close()

	ctx := context.Background()
	client := NewHHClientWithBaseURL(srv.URL, "session=valid")
	client.FastSleep = true

	// 1. Search page captcha
	_, err := client.SearchIDs(ctx, "product", 20)
	if !errors.Is(err, ErrBotChallenge) {
		t.Fatalf("expected ErrBotChallenge on search page, got %v", err)
	}

	// 2. Vacancy detail page captcha
	_, err = client.Get(ctx, "12345")
	if !errors.Is(err, ErrBotChallenge) {
		t.Fatalf("expected ErrBotChallenge on vacancy get, got %v", err)
	}

	// 3. SearchIDs on query surfaces ErrBotChallenge
	_, err = client.SearchIDs(ctx, "product", 20)
	if !errors.Is(err, ErrBotChallenge) {
		t.Fatalf("expected ErrBotChallenge, got %v", err)
	}
}
