package tg_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/tg"
)

func TestFilterHelpers(t *testing.T) {
	if drop, reason := tg.ShouldDrop("Всем привет, ищу работу Product Manager, моё резюме доступно в лс"); !drop || reason != "resume" {
		t.Errorf("expected drop resume, got drop=%v, reason=%s", drop, reason)
	}

	if drop, reason := tg.ShouldDrop("Новый airdrop криптовалюты и криптобиржа с мгновенными выплатами"); !drop || reason != "spam" {
		t.Errorf("expected drop spam, got drop=%v, reason=%s", drop, reason)
	}

	// Short post without link should drop
	if drop, reason := tg.ShouldDrop("Привет, короткий пост без ссылок"); !drop || reason != "short" {
		t.Errorf("expected drop short without link, got drop=%v, reason=%s", drop, reason)
	}

	// Short post with link should NOT drop
	if drop, reason := tg.ShouldDrop("PM в Ozon: https://hh.ru/123"); drop {
		t.Errorf("expected keep short with link, got drop=%v, reason=%s", drop, reason)
	}

	// Post with webinar/event mention in footer should NOT drop if it's a vacancy
	if drop, reason := tg.ShouldDrop("Ищем продакта в финтех. Обязанности: запуск фичей. Запись эфира и вебинар тут: https://example.com"); drop {
		t.Errorf("expected keep post with event footer, got drop=%v, reason=%s", drop, reason)
	}

	// PR / employer branding / rating voting post without hiring intent should drop
	promoPost := "Иногда в карьере случаются повороты. Знакомьтесь, Сергей мечтал стать разработчиком. Поддержите компанию своим голосом в рейтинге работодателей: https://vk.cc/123"
	if drop, reason := tg.ShouldDrop(promoPost); !drop || reason != "no_hiring_signal" {
		t.Errorf("expected drop PR promo post, got drop=%v, reason=%s", drop, reason)
	}

	// Channel article announcement without hiring intent should drop
	articlePost := "В крупной компании внезапно заработал сервер. В статье разбираем анатомию хакерских атак и три типа хакеров. Читайте по ссылке: https://u.habr.com/5Wu8g"
	if drop, reason := tg.ShouldDrop(articlePost); !drop || reason != "no_hiring_signal" {
		t.Errorf("expected drop article post, got drop=%v, reason=%s", drop, reason)
	}

	multi := "1. Dev: https://hh.ru/1\n2. PM: https://hh.ru/2\n3. QA: https://hh.ru/3"
	if !tg.IsMultiVacancyDigest(multi) {
		t.Errorf("expected IsMultiVacancyDigest=true")
	}

	urls := tg.FindExternalURLs("check https://t.me/c/123/456 and https://hh.ru/vacancy/999")
	if len(urls) != 1 || urls[0] != "https://hh.ru/vacancy/999" {
		t.Errorf("unexpected external URLs: %v", urls)
	}

	// External URL prioritised
	txt1 := "Vacancy at Acme https://t.me/recruiter and https://careers.acme.com/apply"
	if u := tg.FirstApplyURL(txt1); u != "https://careers.acme.com/apply" {
		t.Errorf("expected external URL, got %q", u)
	}

	// Public Telegram link when no external URL
	txt2 := "Отклик в лс: https://t.me/hr_lead_bot"
	if u := tg.FirstApplyURL(txt2); u != "https://t.me/hr_lead_bot" {
		t.Errorf("expected public tg link, got %q", u)
	}

	// Private /c/ and join links ignored
	txt3 := "Источник: https://t.me/c/123/456 и https://t.me/+inviteKey"
	if u := tg.FirstApplyURL(txt3); u != "" {
		t.Errorf("expected empty for private tg links, got %q", u)
	}
}

func setupTestStore(t *testing.T, endpoint string) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	_ = st.SetSetting(ctx, "endpoint", endpoint)
	return st
}

func TestEngine_EmptySession(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t, "http://127.0.0.1:9999")
	eng := tg.NewEngine(st, t.TempDir())
	n, err := eng.Run(ctx, 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0, got %d", n)
	}
}

func TestScraper(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Job</title></head><body><h1>Senior Product Manager</h1><p>We are hiring a product lead for our fintech squad.</p></body></html>`))
	}))
	defer srv.Close()

	text, err := tg.ScrapeWebText(ctx, srv.URL)
	if err != nil {
		t.Fatalf("ScrapeWebText failed: %v", err)
	}
	if text == "" {
		t.Error("expected non-empty scraped text")
	}
}
