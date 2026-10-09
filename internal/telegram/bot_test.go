package telegram_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/telegram"
)

func TestBot_SendMessageSuccess(t *testing.T) {
	ctx := context.Background()

	var receivedPayload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot123:ABC/sendMessage" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&receivedPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 42}}`))
	}))
	defer server.Close()

	bot := telegram.NewBot(telegram.BotConfig{
		Token:   "123:ABC",
		BaseURL: server.URL,
	})

	err := bot.SendMessage(ctx, 87654321, "*Test Digest*", "MarkdownV2")
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	if receivedPayload["text"] != "*Test Digest*" {
		t.Errorf("unexpected text received: %v", receivedPayload["text"])
	}
	if receivedPayload["parse_mode"] != "MarkdownV2" {
		t.Errorf("unexpected parse_mode received: %v", receivedPayload["parse_mode"])
	}
}

func TestBot_DeliverDigestToStore(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true, "result": {"message_id": 99}}`))
	}))
	defer server.Close()

	bot := telegram.NewBot(telegram.BotConfig{
		Token:   "123:ABC",
		BaseURL: server.URL,
	})

	err = bot.DeliverDigest(ctx, st, 87654321, "Daily Digest Content")
	if err != nil {
		t.Fatalf("DeliverDigest failed: %v", err)
	}

	// Verify digest record in database
	lastDigest, err := st.GetLastDigest(ctx)
	if err != nil {
		t.Fatalf("GetLastDigest failed: %v", err)
	}
	if lastDigest == nil {
		t.Fatal("expected last digest record in database")
	}
	if lastDigest.DigestText != "Daily Digest Content" {
		t.Errorf("unexpected saved digest text: %q", lastDigest.DigestText)
	}
	if lastDigest.Status != "delivered" {
		t.Errorf("unexpected digest status: %q", lastDigest.Status)
	}
}

func TestCheckHealth(t *testing.T) {
	ctx := context.Background()

	// Healthy server
	serverOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer serverOK.Close()

	statusOK := telegram.CheckHealth(ctx, serverOK.URL)
	if !statusOK.IsHealthy {
		t.Errorf("expected healthy status for %s, got: %+v", serverOK.URL, statusOK)
	}

	// Unreachable server
	statusDown := telegram.CheckHealth(ctx, "http://127.0.0.1:59999")
	if statusDown.IsHealthy {
		t.Errorf("expected unhealthy status for invalid port, got: %+v", statusDown)
	}
}
