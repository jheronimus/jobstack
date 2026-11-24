package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestTGTextFilters(t *testing.T) {
	t.Run("ShouldDrop", func(t *testing.T) {
		cases := []struct {
			text       string
			wantDrop   bool
			wantReason string
		}{
			{"Привет!", true, "too_short"},
			{"PM в Ozon: https://hh.ru/123", false, ""},
			{"Ищем продакта в финтех. Обязанности: запуск фичей.", false, ""},
		}
		for _, tc := range cases {
			drop, reason := ShouldDrop(tc.text)
			if drop != tc.wantDrop || reason != tc.wantReason {
				t.Errorf("ShouldDrop(%q) = (%v, %q), want (%v, %q)", tc.text, drop, reason, tc.wantDrop, tc.wantReason)
			}
		}
	})

	t.Run("IsMultiVacancyDigest", func(t *testing.T) {
		multi := "1. Dev: https://hh.ru/1\n2. PM: https://hh.ru/2\n3. QA: https://hh.ru/3"
		if !IsMultiVacancyDigest(multi) {
			t.Error("expected IsMultiVacancyDigest=true")
		}
	})

	t.Run("FirstApplyURL", func(t *testing.T) {
		cases := []struct {
			text string
			want string
		}{
			{"Vacancy at Acme https://t.me/recruiter and https://careers.acme.com/apply", "https://careers.acme.com/apply"},
			{"Отклик в лс: https://t.me/hr_lead_bot", "https://t.me/hr_lead_bot"},
			{"Источник: https://t.me/c/123/456 и https://t.me/+inviteKey", ""},
		}
		for _, tc := range cases {
			if got := FirstApplyURL(tc.text); got != tc.want {
				t.Errorf("FirstApplyURL(%q) = %q, want %q", tc.text, got, tc.want)
			}
		}
	})
}

func TestFetchHistory(t *testing.T) {
	t.Run("PlanFloodWait", func(t *testing.T) {
		cases := []struct {
			wait time.Duration
			want FloodWaitAction
		}{
			{0, FloodWaitRetry},
			{FloodWaitBudget, FloodWaitRetry},
			{FloodWaitBudget + time.Second, FloodWaitAbort},
			{30 * time.Minute, FloodWaitAbort},
		}
		for _, tc := range cases {
			if got := PlanFloodWait(tc.wait); got != tc.want {
				t.Errorf("PlanFloodWait(%s) = %v, want %v", tc.wait, got, tc.want)
			}
		}
	})

	t.Run("retries after short flood wait", func(t *testing.T) {
		calls := 0
		history, err := FetchHistory(t.Context(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
			calls++
			if calls == 1 {
				return nil, tgerr.New(420, "FLOOD_WAIT_0")
			}
			return &gotd.MessagesMessages{}, nil
		})
		if err != nil || history == nil || calls != 2 {
			t.Fatalf("got (history=%v, calls=%d, err=%v), want 2 calls", history != nil, calls, err)
		}
	})

	t.Run("aborts immediately on long flood wait", func(t *testing.T) {
		start := time.Now()
		_, err := FetchHistory(t.Context(), 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
			return nil, tgerr.New(420, "FLOOD_WAIT_3600")
		})
		if !errors.Is(err, ErrFloodWaitExceeded) || time.Since(start) > 2*time.Second {
			t.Fatalf("err=%v elapsed=%s", err, time.Since(start))
		}
	})

	t.Run("bounds black-holed request by rpc timeout", func(t *testing.T) {
		_, err := FetchHistory(t.Context(), 50*time.Millisecond, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("honors parent cancel during flood wait sleep", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		_, err := FetchHistory(ctx, 0, func(ctx context.Context) (gotd.MessagesMessagesClass, error) {
			return nil, tgerr.New(420, "FLOOD_WAIT_60")
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestTGClient_SendAndHealth(t *testing.T) {
	sent := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bot12345:token/sendMessage" {
			sent = true
			_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 100}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer ts.Close()

	client := NewTGClientWithBaseURL(ts.URL, "12345:token", 987654321)
	if err := client.Send(t.Context(), "Hello world daily digest"); err != nil || !sent {
		t.Fatalf("Send err=%v sent=%v", err, sent)
	}
	status, err := client.CheckHealth(t.Context())
	if err != nil || !status.IsHealthy {
		t.Fatalf("CheckHealth = (%+v, %v)", status, err)
	}
}

func TestScrapeWebText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body>
			<nav><a href="/">Home</a></nav>
			<article><h1>Senior Product Manager</h1><p>We are hiring a product lead for our fintech squad.</p></article>
			<footer>Cookie policy.</footer>
		</body></html>`))
	}))
	defer srv.Close()

	text, err := ScrapeWebText(t.Context(), srv.URL)
	if err != nil {
		t.Fatalf("ScrapeWebText: %v", err)
	}
	if !strings.Contains(text, "Senior Product Manager") || strings.Contains(text, "Cookie policy") {
		t.Errorf("ScrapeWebText = %q", text)
	}
}

func TestTGHelpers(t *testing.T) {
	t.Run("CommitEligibleChannels", func(t *testing.T) {
		eligible := CommitEligibleChannels(map[int64]int{1: 10, 2: 5, 3: 8}, map[int64]int{1: 10, 2: 4, 3: 8})
		if len(eligible) != 2 || eligible[0] != 1 || eligible[1] != 3 {
			t.Fatalf("eligible = %v, want [1 3]", eligible)
		}
	})

	t.Run("InviteHashFromLink", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
			ok   bool
		}{
			{"https://t.me/+uMBmjkJeSAgxMTJi", "uMBmjkJeSAgxMTJi", true},
			{"https://t.me/joinchat/4CTgsQGQG-owOTBi", "4CTgsQGQG-owOTBi", true},
			{"t.me/+abc123", "abc123", true},
			{"https://t.me/+abc123?foo=bar", "abc123", true},
			{"https://t.me/somechannel", "", false},
			{"@theyseeku", "", false},
		}
		for _, tc := range cases {
			if got, ok := InviteHashFromLink(tc.in); got != tc.want || ok != tc.ok {
				t.Errorf("InviteHashFromLink(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		}
	})

	t.Run("UsernameFromTarget and IsInviteTarget", func(t *testing.T) {
		if u, ok := UsernameFromTarget("https://t.me/theyseeku"); !ok || u != "theyseeku" {
			t.Errorf("UsernameFromTarget = (%q, %v)", u, ok)
		}
		if _, ok := UsernameFromTarget("https://t.me/+uMBmjkJeSAgxMTJi"); ok {
			t.Error("expected invite link not to parse as username")
		}
		if !IsInviteTarget("https://t.me/+uMBmjkJeSAgxMTJi") || IsInviteTarget("@theyseeku") {
			t.Error("unexpected IsInviteTarget result")
		}
	})

	t.Run("Updates helpers", func(t *testing.T) {
		updates := &gotd.Updates{
			Chats: []gotd.ChatClass{
				&gotd.ChatForbidden{Title: "forbidden"},
				&gotd.Channel{ID: 1569206432, AccessHash: -497, Title: "Воркхаб"},
			},
		}
		if got := ChatTitleFromUpdates(updates); got != "Воркхаб" {
			t.Errorf("ChatTitleFromUpdates = %q", got)
		}
		if ch, ok := InputPeerFromUpdates(updates).(*gotd.InputPeerChannel); !ok || ch.ChannelID != 1569206432 {
			t.Errorf("InputPeerFromUpdates unexpected")
		}
		if peer := InputPeerFromUpdates(&gotd.UpdatesTooLong{}); peer != nil {
			t.Errorf("expected nil peer for UpdatesTooLong")
		}
	})
}

func TestTGEngine_Run(t *testing.T) {
	t.Run("empty session returns 0", func(t *testing.T) {
		ctx := t.Context()
		st, err := OpenInMemory(ctx)
		if err != nil {
			t.Fatalf("OpenInMemory: %v", err)
		}
		defer st.Close()

		n, err := NewTGEngine(st, t.TempDir()).Run(ctx, 10, nil)
		if err != nil || n != 0 {
			t.Fatalf("Run = (%d, %v), want (0, nil)", n, err)
		}
	})

	t.Run("processes real tg fixture into job", func(t *testing.T) {
		tgPayload, err := os.ReadFile("testdata/tg_ad_digest.json")
		if err != nil {
			t.Fatalf("read testdata/tg_ad_digest.json: %v", err)
		}

		llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/v1/systemone" || r.URL.Path == "/decide" {
				_, _ = w.Write([]byte(`{"answers":{"is_job":{"type":"noul","noul":0.90}}}`))
				return
			}
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			rawReq, _ := json.Marshal(req)
			reqStr := string(rawReq)
			var content string
			switch {
			case strings.Contains(reqStr, "vacancies"):
				content = `{"vacancies":[{"title":"HR менеджер","text":"Ищем HR менеджера в Мебель для людей, удалёнка.","url":"https://t.me/distantsiya/38765"}]}`
			case strings.Contains(reqStr, "fit_reason"):
				content = `{"is_target_role":true,"is_engineering":false,"is_entry_level":false,"country":"Россия","town":"Москва","work_mode":"remote","fit_reason":"Match"}`
			default:
				content = `{"is_job":true,"title":"HR менеджер","company":"Мебель для людей","work_mode":"remote","country":"Россия","town":"Москва","summary":"• Подбор персонала"}`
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

		var post Post
		if err := json.Unmarshal(tgPayload, &post); err != nil {
			t.Fatalf("unmarshal tg fixture: %v", err)
		}
		post.Date = time.Now().UTC()
		freshPayload, _ := json.Marshal(post)

		_, err = st.SaveRawAds(ctx, []RawAd{{
			ID:          "tg:1000735083:38765",
			Source:      "telegram",
			TGID:        "1000735083:38765",
			Payload:     string(freshPayload),
			PublishedAt: post.Date,
		}})
		if err != nil {
			t.Fatalf("SaveRawAds: %v", err)
		}

		eng := &TGEngine{st: st, configDir: t.TempDir(), SkipFetch: true}
		n, err := eng.Run(ctx, 0, nil)
		if err != nil || n != 1 {
			t.Fatalf("Run = (%d, %v), want (1, nil)", n, err)
		}
		if job, err := st.GetJobByAdsID(ctx, "tg:1000735083:38765#1"); err != nil || job == nil || !job.IsEligible {
			t.Fatalf("saved job = (%+v, %v)", job, err)
		}
		if pending, _ := st.GetPendingRawAds(ctx, 10); len(pending) != 0 {
			t.Fatalf("pending = %d, want 0", len(pending))
		}
	})

	t.Run("retains pending multi-vacancy digest on split error", func(t *testing.T) {
		ctx := t.Context()
		st, err := OpenInMemory(ctx)
		if err != nil {
			t.Fatalf("OpenInMemory: %v", err)
		}
		defer st.Close()
		_ = st.SetSetting(ctx, "endpoint", "http://127.0.0.1:1")

		_, _ = st.SaveRawAds(ctx, []RawAd{{
			ID:          "tg:999:1",
			Source:      "telegram",
			TGID:        "999:1",
			Payload:     `{"id":"tg:999:1","channel_id":999,"channel":"digest_chan","text":"Подборка:\n1. PM: https://hh.ru/1\n2. Marketing: https://hh.ru/2\n3. Growth: https://hh.ru/3"}`,
			PublishedAt: time.Now().UTC(),
		}})

		eng := &TGEngine{st: st, configDir: t.TempDir(), SkipFetch: true}
		_, _ = eng.Run(ctx, 0, nil)

		if pending, _ := st.GetPendingRawAds(ctx, 10); len(pending) != 1 || pending[0].ID != "tg:999:1" {
			t.Fatalf("expected post retained pending on split error, got %+v", pending)
		}
	})
}
