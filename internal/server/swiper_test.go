package server_test

import (
	"jobstack/internal/model"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/server"
)

func setupSwiperStore(t *testing.T) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveRawAds(ctx, []model.RawAd{
		{ID: "tg:-100123456789:451", Fingerprint: "fp:swipe1", Source: "telegram", Payload: "{}", PublishedAt: now},
		{ID: "tg:-100123456789:452", Fingerprint: "fp:swipe2", Source: "telegram", Payload: "{}", PublishedAt: now},
	}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}
	if err := st.MarkAdsProcessed(ctx, []string{"tg:-100123456789:451", "tg:-100123456789:452"}); err != nil {
		t.Fatalf("MarkAdsProcessed failed: %v", err)
	}
	if _, err := st.SaveJobs(ctx, []model.Job{
		{AdsID: "tg:-100123456789:451", Title: "Growth Lead", Employer: "Acme", Location: "Moscow", WorkMode: "hybrid", Salary: "250k", Body: "Lead growth"},
		{AdsID: "tg:-100123456789:452", Title: "PM", Employer: "Beta", Location: "Remote", WorkMode: "remote", Salary: "300k", Body: "Run product"},
	}); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}
	return st
}

func TestSwiperPage_HTTPServe(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	// /swiper redirects to /swiper/ so relative asset/api URLs resolve.
	req := httptest.NewRequest(http.MethodGet, "/swiper", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("expected 308 on /swiper, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/swiper/" {
		t.Errorf("expected Location /swiper/, got %s", loc)
	}

	for _, path := range []string{"/swiper/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d", path, rec.Code)
		}
		body := rec.Body.String()
		for _, frag := range []string{"swiper.css", "swiper.js"} {
			if !strings.Contains(body, frag) {
				t.Errorf("expected page %s to reference %q", path, frag)
			}
		}
	}
}

func TestSwiperPage_Subpath404(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	req := httptest.NewRequest(http.MethodGet, "/swiper/not-a-route", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestSwiperStaticAssets(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	for _, asset := range []string{"/swiper/static/swiper.css", "/swiper/static/swiper.js"} {
		req := httptest.NewRequest(http.MethodGet, asset, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 on %s, got %d", asset, rec.Code)
		}
	}
}

func TestSwiperDeckEndpoint(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	req := httptest.NewRequest(http.MethodGet, "/swiper/api/deck", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp struct {
		Cards []struct {
			AdsID       string `json:"ads_id"`
			Title       string `json:"title"`
			Employer    string `json:"employer"`
			URL         string `json:"url"`
			RetrievedAt string `json:"retrieved_at"`
		} `json:"cards"`
		RemainingToday int `json:"remaining_today"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad JSON: %v", err)
	}
	if len(resp.Cards) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(resp.Cards))
	}
	first := resp.Cards[0]
	if first.AdsID == "" || first.Title == "" {
		t.Errorf("expected populated card, got %+v", first)
	}
	if first.URL == "" {
		t.Errorf("expected primary URL to be resolved, got %q", first.URL)
	}
	if first.RetrievedAt == "" {
		t.Errorf("expected retrieved_at timestamp, got empty")
	}
	if resp.RemainingToday != 0 {
		t.Errorf("expected remaining_today 0 with a full deck, got %d", resp.RemainingToday)
	}
}

func TestSwiperVerdictEndpoint(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	// 1. Valid verdict -> 200, persisted
	body := `{"ads_id":"tg:-100123456789:451","verdict":true}`
	req := httptest.NewRequest(http.MethodPost, "/swiper/api/verdict", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	v, err := st.GetLeaderboardVerdict(context.Background(), "tg:-100123456789:451")
	if err != nil || v == nil || !v.Verdict {
		t.Fatalf("verdict not persisted: %v (err: %v)", v, err)
	}

	// 2. Missing ads_id -> 400
	req2 := httptest.NewRequest(http.MethodPost, "/swiper/api/verdict", strings.NewReader(`{"verdict":true}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing ads_id, got %d", rec2.Code)
	}

	// 3. Malformed JSON -> 400
	req3 := httptest.NewRequest(http.MethodPost, "/swiper/api/verdict", strings.NewReader(`not json`))
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	srv.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for malformed JSON, got %d", rec3.Code)
	}
}

func TestSwiperBugEndpoint(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	// 1. Valid bug with note -> 200, persisted
	body := `{"ads_id":"tg:-100123456789:451","note":"salary parse broken"}`
	req := httptest.NewRequest(http.MethodPost, "/swiper/api/bug", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	b, err := st.BugReportByAdsID(context.Background(), "tg:-100123456789:451")
	if err != nil || b == nil || b.Note != "salary parse broken" {
		t.Fatalf("bug not persisted: %v (err: %v)", b, err)
	}

	// 2. Empty note -> 400
	req2 := httptest.NewRequest(http.MethodPost, "/swiper/api/bug", strings.NewReader(`{"ads_id":"tg:-100123456789:452","note":"  "}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for empty note, got %d", rec2.Code)
	}
}

func TestSwiperUndoEndpoint(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	post := func(path, payload string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	// Seed a verdict and a bug.
	if code := post("/swiper/api/verdict", `{"ads_id":"tg:-100123456789:451","verdict":true}`); code != http.StatusOK {
		t.Fatalf("verdict seed: expected 200, got %d", code)
	}
	if code := post("/swiper/api/bug", `{"ads_id":"tg:-100123456789:452","note":"broken"}`); code != http.StatusOK {
		t.Fatalf("bug seed: expected 200, got %d", code)
	}

	// Undo the bug.
	if code := post("/swiper/api/undo", `{"ads_id":"tg:-100123456789:452","action":"bug"}`); code != http.StatusOK {
		t.Fatalf("undo bug: expected 200, got %d", code)
	}
	if b, err := st.BugReportByAdsID(context.Background(), "tg:-100123456789:452"); err != nil || b != nil {
		t.Fatalf("bug row should be gone: %v (err: %v)", b, err)
	}

	// Undo the verdict.
	if code := post("/swiper/api/undo", `{"ads_id":"tg:-100123456789:451","action":"verdict"}`); code != http.StatusOK {
		t.Fatalf("undo verdict: expected 200, got %d", code)
	}
	if v, err := st.GetLeaderboardVerdict(context.Background(), "tg:-100123456789:451"); err != nil || v != nil {
		t.Fatalf("verdict row should be gone: %v (err: %v)", v, err)
	}

	// Both ads are back in the deck.
	req := httptest.NewRequest(http.MethodGet, "/swiper/api/deck", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var resp struct {
		Cards []server.Card `json:"cards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad deck JSON: %v", err)
	}
	if len(resp.Cards) != 2 {
		t.Errorf("expected 2 cards after undo, got %d: %+v", len(resp.Cards), resp.Cards)
	}

	// Validation: bad action and missing ads_id.
	if code := post("/swiper/api/undo", `{"ads_id":"tg:-100123456789:451","action":"bogus"}`); code != http.StatusBadRequest {
		t.Errorf("expected 400 for bad action, got %d", code)
	}
	if code := post("/swiper/api/undo", `{"action":"verdict"}`); code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing ads_id, got %d", code)
	}
}

func TestSwiperDeck_ExcludesSearchedAndSwiped(t *testing.T) {
	st := setupSwiperStore(t)
	srv := server.New(st, server.Config{ConfigDir: t.TempDir()})

	// Swipe one, bug the other.
	if err := st.AddVerdict(context.Background(), model.LeaderboardVerdict{AdsID: "tg:-100123456789:451", Verdict: true, ReviewedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("AddVerdict failed: %v", err)
	}
	if err := st.ReportBug(context.Background(), model.BugReport{AdsID: "tg:-100123456789:452", Note: "nope", FiledAt: time.Now().UTC()}); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/swiper/api/deck", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	var resp struct {
		Cards          []server.Card `json:"cards"`
		RemainingToday int           `json:"remaining_today"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad JSON: %v", err)
	}
	if len(resp.Cards) != 0 {
		t.Errorf("expected empty deck after reviewing all, got %+v", resp.Cards)
	}
}
