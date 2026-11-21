package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestFilterHelpers(t *testing.T) {
	if drop, reason := ShouldDrop("Всем привет, ищу работу Product Manager, моё резюме доступно в лс"); !drop || reason != "resume" {
		t.Errorf("expected drop resume, got drop=%v, reason=%s", drop, reason)
	}

	if drop, reason := ShouldDrop("Новый airdrop криптовалюты и криптобиржа с мгновенными выплатами"); !drop || reason != "spam" {
		t.Errorf("expected drop spam, got drop=%v, reason=%s", drop, reason)
	}

	if drop, reason := ShouldDrop("Привет, короткий пост без ссылок"); !drop || reason != "short" {
		t.Errorf("expected drop short without link, got drop=%v, reason=%s", drop, reason)
	}

	if drop, reason := ShouldDrop("PM в Ozon: https://hh.ru/123"); drop {
		t.Errorf("expected keep short with link, got drop=%v, reason=%s", drop, reason)
	}

	if drop, reason := ShouldDrop("Ищем продакта в финтех. Обязанности: запуск фичей. Запись эфира и вебинар тут: https://example.com"); drop {
		t.Errorf("expected keep post with event footer, got drop=%v, reason=%s", drop, reason)
	}

	promoPost := "Иногда в карьере случаются повороты. Знакомьтесь, Сергей мечтал стать разработчиком. Поддержите компанию своим голосом в рейтинге работодателей: https://vk.cc/123"
	if drop, reason := ShouldDrop(promoPost); !drop || reason != "no_hiring_signal" {
		t.Errorf("expected drop PR promo post, got drop=%v, reason=%s", drop, reason)
	}

	articlePost := "В крупной компании внезапно заработал сервер. В статье разбираем анатомию хакерских атак и три типа хакеров. Читайте по ссылке: https://u.habr.com/5Wu8g"
	if drop, reason := ShouldDrop(articlePost); !drop || reason != "no_hiring_signal" {
		t.Errorf("expected drop article post, got drop=%v, reason=%s", drop, reason)
	}

	multi := "1. Dev: https://hh.ru/1\n2. PM: https://hh.ru/2\n3. QA: https://hh.ru/3"
	if !IsMultiVacancyDigest(multi) {
		t.Errorf("expected IsMultiVacancyDigest=true")
	}

	txt1 := "Vacancy at Acme https://t.me/recruiter and https://careers.acme.com/apply"
	if u := FirstApplyURL(txt1); u != "https://careers.acme.com/apply" {
		t.Errorf("expected external URL, got %q", u)
	}

	txt2 := "Отклик в лс: https://t.me/hr_lead_bot"
	if u := FirstApplyURL(txt2); u != "https://t.me/hr_lead_bot" {
		t.Errorf("expected public tg link, got %q", u)
	}

	txt3 := "Источник: https://t.me/c/123/456 и https://t.me/+inviteKey"
	if u := FirstApplyURL(txt3); u != "" {
		t.Errorf("expected empty for private tg links, got %q", u)
	}
}

func TestPlanFloodWait(t *testing.T) {
	tests := []struct {
		name string
		wait time.Duration
		want FloodWaitAction
	}{
		{"zero waits retry", 0, FloodWaitRetry},
		{"budget waits retry", FloodWaitBudget, FloodWaitRetry},
		{"beyond budget aborts", FloodWaitBudget + time.Second, FloodWaitAbort},
		{"half-hour waits abort", 30 * time.Minute, FloodWaitAbort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PlanFloodWait(tt.wait); got != tt.want {
				t.Fatalf("PlanFloodWait(%s) = %v, want %v", tt.wait, got, tt.want)
			}
		})
	}
}

func TestFetchHistorySuccess(t *testing.T) {
	calls := 0
	history, err := FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return &gotd.MessagesMessages{}, nil
	})
	if err != nil {
		t.Fatalf("FetchHistory: %v", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1", calls)
	}
	if history == nil {
		t.Fatal("history is nil")
	}
}

func TestFetchHistoryRetriesAfterFloodWait(t *testing.T) {
	calls := 0
	history, err := FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		if calls == 1 {
			return nil, tgerr.New(420, "FLOOD_WAIT_0")
		}
		return &gotd.MessagesMessages{}, nil
	})
	if err != nil {
		t.Fatalf("FetchHistory: %v", err)
	}
	if calls != 2 {
		t.Fatalf("invoke calls = %d, want 2 (flood-wait retry)", calls)
	}
	if history == nil {
		t.Fatal("history is nil")
	}
}

func TestFetchHistoryAbortsOnLongFloodWait(t *testing.T) {
	calls := 0
	start := time.Now()
	_, err := FetchHistory(context.Background(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return nil, tgerr.New(420, "FLOOD_WAIT_3600")
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrFloodWaitExceeded) {
		t.Fatalf("FetchHistory error = %v, want ErrFloodWaitExceeded", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1 (no retry after abort)", calls)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("abort took %s, want immediate return without sleeping", elapsed)
	}
}

func TestFetchHistoryBoundsBlackHoledRequest(t *testing.T) {
	start := time.Now()
	_, err := FetchHistory(context.Background(), 50*time.Millisecond, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("FetchHistory error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("black-holed request took %s, want it bounded by the RPC timeout", elapsed)
	}
}

func TestFetchHistoryFloodWaitSleepHonorsParentCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := FetchHistory(ctx, 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
		calls++
		return nil, tgerr.New(420, "FLOOD_WAIT_60")
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FetchHistory error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("invoke calls = %d, want 1 (canceled while sleeping)", calls)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancel took %s, want near-instant response", elapsed)
	}
}

func TestClient_SendSuccess(t *testing.T) {
	sent := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bot12345:token/sendMessage" {
			sent = true
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 100}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	client := NewTGClientWithBaseURL(ts.URL, "12345:token", 987654321)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := client.Send(ctx, "Hello world daily digest")
	if err != nil {
		t.Fatalf("unexpected send error: %v", err)
	}
	if !sent {
		t.Error("expected message to be sent to test server")
	}
}

func TestClient_CheckHealth(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer ts.Close()

	client := NewTGClientWithBaseURL(ts.URL, "", 0)
	status, err := client.CheckHealth(context.Background())
	if err != nil {
		t.Fatalf("unexpected health error: %v", err)
	}
	if !status.IsHealthy {
		t.Errorf("expected healthy=true, got %v", status.IsHealthy)
	}
}

func TestScraper(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Job</title></head><body><h1>Senior Product Manager</h1><p>We are hiring a product lead for our fintech squad.</p></body></html>`))
	}))
	defer srv.Close()

	text, err := ScrapeWebText(ctx, srv.URL)
	if err != nil {
		t.Fatalf("ScrapeWebText failed: %v", err)
	}
	if text == "" {
		t.Error("expected non-empty scraped text")
	}
}

func TestEngine_EmptySession(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	defer func() { _ = st.Close() }()

	eng := NewTGEngine(st, t.TempDir())
	n, err := eng.Run(ctx, 10, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0, got %d", n)
	}
}

func TestCommitEligibleChannels(t *testing.T) {
	fetched := map[int64]int{
		1: 10,
		2: 5,
		3: 8,
	}
	processed := map[int64]int{
		1: 10,
		2: 4, // partial
		3: 8,
	}
	eligible := CommitEligibleChannels(fetched, processed)
	if len(eligible) != 2 || eligible[0] != 1 || eligible[1] != 3 {
		t.Fatalf("unexpected eligible channels: %v", eligible)
	}
}

func TestInviteHashFromLink(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://t.me/+uMBmjkJeSAgxMTJi", "uMBmjkJeSAgxMTJi", true},
		{"https://t.me/joinchat/4CTgsQGQG-owOTBi", "4CTgsQGQG-owOTBi", true},
		{"t.me/+abc123", "abc123", true},
		{"https://t.me/+abc123?foo=bar", "abc123", true},
		{"", "", false},
		{"https://t.me/somechannel", "", false},
		{"https://t.me/+", "", false},
		{"https://t.me/joinchat/", "", false},
		{"https://example.com/+abc", "", false},
		{"@theyseeku", "", false},
		{"somechannel", "", false},
	}
	for _, tc := range cases {
		got, ok := InviteHashFromLink(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("InviteHashFromLink(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestChatTitleFromUpdates(t *testing.T) {
	updates := &gotd.Updates{
		Chats: []gotd.ChatClass{
			&gotd.ChatForbidden{Title: "forbidden"},
			&gotd.Channel{Title: "Воркхаб"},
		},
	}
	if got := ChatTitleFromUpdates(updates); got != "Воркхаб" {
		t.Errorf("ChatTitleFromUpdates = %q, want %q", got, "Воркхаб")
	}
	if got := ChatTitleFromUpdates(&gotd.UpdatesTooLong{}); got != "" {
		t.Errorf("ChatTitleFromUpdates(UpdatesTooLong) = %q, want empty", got)
	}
	if got := ChatTitleFromUpdates(&gotd.Updates{Chats: []gotd.ChatClass{}}); got != "" {
		t.Errorf("ChatTitleFromUpdates(no chats) = %q, want empty", got)
	}
}

func TestUsernameFromTarget(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"@theyseeku", "theyseeku", true},
		{"theyseeku", "theyseeku", true},
		{"https://t.me/theyseeku", "theyseeku", true},
		{"t.me/theypaywell?foo=bar", "theypaywell", true},
		{"@theypaywell ", "theypaywell", true},
		{"", "", false},
		{"https://t.me/+uMBmjkJeSAgxMTJi", "", false},
		{"https://t.me/joinchat/abc", "", false},
		{"https://t.me/", "", false},
		{"@some name", "", false},
	}
	for _, tc := range cases {
		got, ok := UsernameFromTarget(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("UsernameFromTarget(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestIsInviteTarget(t *testing.T) {
	invites := []string{"https://t.me/+uMBmjkJeSAgxMTJi", "t.me/joinchat/abc", "+abc", "https://t.me/+abc?x=1"}
	for _, in := range invites {
		if !IsInviteTarget(in) {
			t.Errorf("IsInviteTarget(%q) = false, want true", in)
		}
	}
	usernames := []string{"@theyseeku", "theypaywell", "https://t.me/horseatwork", "", "t.me/"}
	for _, in := range usernames {
		if IsInviteTarget(in) {
			t.Errorf("IsInviteTarget(%q) = true, want false", in)
		}
	}
}

func TestInputPeerFromUpdates(t *testing.T) {
	updates := &gotd.Updates{
		Chats: []gotd.ChatClass{
			&gotd.Channel{ID: 1569206432, AccessHash: -4973457448502308302, Title: "ВоркХаб"},
		},
	}
	peer := InputPeerFromUpdates(updates)
	ch, ok := peer.(*gotd.InputPeerChannel)
	if !ok || ch.ChannelID != 1569206432 || ch.AccessHash != -4973457448502308302 {
		t.Fatalf("unexpected peer: %#v", peer)
	}

	if peer := InputPeerFromUpdates(&gotd.Updates{Chats: []gotd.ChatClass{&gotd.Chat{ID: 42}}}); peer == nil {
		t.Fatal("expected InputPeerChat for basic chat, got nil")
	}

	if peer := InputPeerFromUpdates(&gotd.UpdatesTooLong{}); peer != nil {
		t.Fatalf("expected nil for non-Updates, got %#v", peer)
	}
	if peer := InputPeerFromUpdates(&gotd.Updates{}); peer != nil {
		t.Fatalf("expected nil for empty chats, got %#v", peer)
	}
}

func TestMuteUntilForever(t *testing.T) {
	if got := MuteUntilForever(); got != 2147483647 {
		t.Fatalf("MuteUntilForever = %d, want 2147483647", got)
	}
}

func TestProcessPost_MultiVacancyDigest_ErrorRetained(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	_ = st.SetSetting(ctx, "endpoint", "http://127.0.0.1:54321")

	eng := NewTGEngine(st, t.TempDir())
	post := Post{
		ID:        "tg:999:1",
		ChannelID: 999,
		Channel:   "test_digest_chan",
		Date:      time.Now().UTC(),
		Text:      "Подборка вакансий:\n1. Product Manager: https://hh.ru/1\n2. Marketing Lead: https://hh.ru/2\n3. Growth Lead: https://hh.ru/3",
	}

	_, err = eng.processPost(ctx, post)
	if err == nil || !strings.Contains(err.Error(), "split multi-vacancy digest") {
		t.Fatalf("expected 'split multi-vacancy digest' error, got %v", err)
	}

	pending, err := st.GetPendingRawAds(ctx, 10)
	if err != nil {
		t.Fatalf("GetPendingRawAds failed: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != post.ID {
		t.Fatalf("expected post to remain pending, got %+v", pending)
	}
}

func TestTGEngine_ReprocessPending(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	rawAd := RawAd{
		ID:          "tg:111:1",
		Source:      "telegram",
		Payload:     `{"id":"tg:111:1","channel_id":111,"channel":"spam_chan","text":"Продам гараж без ссылок"}`,
		PublishedAt: time.Now().UTC(),
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{rawAd}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	eng := NewTGEngine(st, t.TempDir())
	n, err := eng.ReprocessPending(ctx)
	if err != nil {
		t.Fatalf("ReprocessPending failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0 saved jobs from spam, got %d", n)
	}

	pending, err := st.GetPendingRawAds(ctx, 10)
	if err != nil {
		t.Fatalf("GetPendingRawAds failed: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending ads, got %d", len(pending))
	}
}

func TestProcessPost_MultiVacancyDigest_Success(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/systemone" || r.URL.Path == "/decide" {
			_, _ = w.Write([]byte(`{"model":"laya","answers":{"is_job":{"type":"noul","noul":0.85}}}`))
			return
		}

		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		lastContent := ""
		if len(messages) > 0 {
			if m, ok := messages[len(messages)-1].(map[string]any); ok {
				lastContent, _ = m["content"].(string)
			}
		}

		var content string
		if strings.Contains(lastContent, "Раздели этот дайджест") {
			content = `{"vacancies":[{"title":"Product Lead","text":"Ищем Product Lead в Яндекс, Москва. Удаленка.","url":"https://hh.ru/123"}]}`
		} else if strings.Contains(lastContent, "Оцени эту вакансию") {
			content = `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"country":"Россия","town":"Москва","work_mode":"remote","fit_reason":"Целевая роль"}`
		} else {
			content = `{"is_job":true,"title":"Product Lead","company":"Яндекс","work_mode":"remote","country":"Россия","town":"Москва","summary":"Руководство продуктом"}`
		}

		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": content}},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	_ = st.SetSetting(ctx, "endpoint", srv.URL)

	eng := NewTGEngine(st, t.TempDir())
	post := Post{
		ID:        "tg:999:1",
		ChannelID: 999,
		Channel:   "digest_chan",
		MessageID: 1,
		Date:      time.Now().UTC(),
		Text:      "Дайджест вакансий недели:\n1. Product Lead: https://hh.ru/123\n2. Data Analyst: https://hh.ru/456\n3. Marketer: https://hh.ru/789",
	}

	saved, err := eng.processPost(ctx, post)
	if err != nil {
		t.Fatalf("processPost failed: %v", err)
	}
	if saved != 1 {
		t.Fatalf("expected 1 saved job, got %d", saved)
	}

	// Verify subID in jobs table without foreign key violation
	job, err := st.GetJobByAdsID(ctx, "tg:999:1#1")
	if err != nil || job == nil {
		t.Fatalf("GetJobByAdsID(tg:999:1#1) failed: %v", err)
	}
	if job.Title != "Product Lead" || !job.IsEligible {
		t.Fatalf("unexpected job data: %+v", job)
	}

	// Verify sub-ad in ads table
	var subAdCount int
	err = st.DB().QueryRowContext(ctx, "SELECT count(*) FROM ads WHERE id = 'tg:999:1#1' AND processed_at IS NOT NULL").Scan(&subAdCount)
	if err != nil || subAdCount != 1 {
		t.Fatalf("expected sub-ad in ads table, got count=%d, err=%v", subAdCount, err)
	}

	// Verify parent ad is marked processed
	var parentProcessed int
	err = st.DB().QueryRowContext(ctx, "SELECT count(*) FROM ads WHERE id = 'tg:999:1' AND processed_at IS NOT NULL").Scan(&parentProcessed)
	if err != nil || parentProcessed != 1 {
		t.Fatalf("expected parent ad to be processed, got count=%d, err=%v", parentProcessed, err)
	}
}

func TestTGEngine_ReprocessBetween(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	rawAd := RawAd{
		ID:          "tg:222:1",
		Source:      "telegram",
		Payload:     `{"id":"tg:222:1","channel_id":222,"channel":"spam_chan","text":"Скидки на курсы"}`,
		PublishedAt: time.Now().UTC(),
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{rawAd}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	eng := NewTGEngine(st, t.TempDir())
	since := time.Now().UTC().Add(-1 * time.Hour)
	until := time.Now().UTC().Add(1 * time.Hour)
	n, err := eng.ReprocessBetween(ctx, since, until)
	if err != nil {
		t.Fatalf("ReprocessBetween failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}
}
