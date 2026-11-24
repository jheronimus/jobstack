package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCleanHTML(t *testing.T) {
	raw := `<p>Привет, мир!<br>Мы ищем разработчика.</p><ul><li>Опыт от 3 лет</li></ul>`
	got := CleanHTML(raw)
	if !strings.Contains(got, "Привет, мир!") || !strings.Contains(got, "Опыт от 3 лет") {
		t.Errorf("CleanHTML = %q", got)
	}
}

func TestParseQueries(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{`["product manager", "маркетолог"]`, 2},
		{`product manager, маркетолог, lead`, 3},
		{"", 0},
	}
	for _, tc := range cases {
		if got := ParseQueries(tc.input); len(got) != tc.want {
			t.Errorf("ParseQueries(%q) len = %d, want %d", tc.input, len(got), tc.want)
		}
	}
}

func TestHHClient(t *testing.T) {
	t.Run("auth search and get", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "my_resumes"):
				_, _ = w.Write([]byte(`{"applicantResumes":[{"_attributes":{"hash":"res1","title":"Product Manager","canTouch":true}}]}`))
			case strings.Contains(r.URL.Path, "search/vacancy"):
				if r.URL.Query().Get("order_by") != "publication_time" {
					t.Errorf("order_by = %q, want publication_time", r.URL.Query().Get("order_by"))
				}
				if r.URL.Query().Get("text") == "all_test" && r.URL.Query().Get("search_field") != "" {
					t.Errorf("search_field = %q, want empty for all:", r.URL.Query().Get("search_field"))
				} else if r.URL.Query().Get("text") == "product" && r.URL.Query().Get("search_field") != "name" {
					t.Errorf("search_field = %q, want name", r.URL.Query().Get("search_field"))
				}
				_, _ = w.Write([]byte(`<a href="/vacancy/12345">Vacancy 1</a>`))
			case strings.Contains(r.URL.Path, "vacancy/12345"):
				_, _ = w.Write([]byte(`<script type="application/ld+json">{"@type":"JobPosting","title":"Senior Product Manager","description":"Lead product","hiringOrganization":{"name":"Yandex"},"jobLocation":{"address":{"addressLocality":"Москва"}}}</script>`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := t.Context()
		client := NewHHClientWithBaseURL(srv.URL, "session=valid;_xsrf=token")
		client.FastSleep = true

		if err := client.Auth(ctx); err != nil {
			t.Fatalf("Auth: %v", err)
		}
		ids, err := client.SearchIDs(ctx, "product", 20)
		if err != nil || len(ids) != 1 || ids[0] != "12345" {
			t.Fatalf("SearchIDs = (%v, %v), want ([12345], nil)", ids, err)
		}
		vac, err := client.Get(ctx, ids[0])
		if err != nil || vac.ID != "12345" || vac.Title != "Senior Product Manager" {
			t.Fatalf("Get = (%+v, %v)", vac, err)
		}
		if _, err := client.SearchIDs(ctx, "all:all_test", 20); err != nil {
			t.Fatalf("SearchIDs(all:): %v", err)
		}
	})

	t.Run("bot challenge detection", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Подтвердите, что вы не робот</title></head><body><form action="/account/captcha"></form></body></html>`))
		}))
		defer srv.Close()

		ctx := t.Context()
		client := NewHHClientWithBaseURL(srv.URL, "session=valid")
		client.FastSleep = true

		if _, err := client.SearchIDs(ctx, "product", 20); !errors.Is(err, ErrBotChallenge) {
			t.Fatalf("SearchIDs err = %v, want ErrBotChallenge", err)
		}
		if _, err := client.Get(ctx, "12345"); !errors.Is(err, ErrBotChallenge) {
			t.Fatalf("Get err = %v, want ErrBotChallenge", err)
		}
	})
}

func TestHHEngine_Run_ProcessesPendingFixture(t *testing.T) {
	hhPayload, err := os.ReadFile("testdata/hh_ad.json")
	if err != nil {
		t.Fatalf("read testdata/hh_ad.json: %v", err)
	}

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/systemone" || r.URL.Path == "/decide" {
			_, _ = w.Write([]byte(`{"answers":{"is_job":{"type":"noul","noul":0.95}}}`))
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		content := `{"is_job":true,"title":"Technical Product Owner","company":"Адвирос","work_mode":"remote","country":"Россия","town":"Москва","summary":"• Управление продуктом"}`
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[0].(map[string]any); ok {
				if sys, _ := m["content"].(string); strings.Contains(sys, "fit_reason") {
					content = `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"country":"Россия","town":"Москва","work_mode":"remote","fit_reason":"Product role"}`
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
		})
	}))
	defer llmSrv.Close()

	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()
	_ = st.SetSetting(ctx, "endpoint", llmSrv.URL)

	_, err = st.SaveRawAds(ctx, []RawAd{{
		ID:          "hh:136456452",
		Source:      "headhunter",
		HHID:        "136456452",
		Payload:     string(hhPayload),
		PublishedAt: time.Now().UTC(),
	}})
	if err != nil {
		t.Fatalf("SaveRawAds: %v", err)
	}

	eng := &HHEngine{st: st, SkipFetch: true}
	n, err := eng.Run(ctx)
	if err != nil {
		t.Fatalf("HHEngine.Run: %v", err)
	}
	if n != 1 {
		t.Fatalf("saved jobs = %d, want 1", n)
	}

	job, err := st.GetJobByAdsID(ctx, "hh:136456452")
	if err != nil || job == nil || !job.IsEligible || job.Title != "Technical Product Owner" {
		t.Fatalf("saved job = (%+v, %v)", job, err)
	}
}
