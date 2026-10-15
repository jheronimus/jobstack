package tg_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"jobstack/internal/tg"
)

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

	client := tg.NewWithBaseURL(ts.URL, "12345:token", 987654321)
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

	client := tg.NewWithBaseURL(ts.URL, "", 0)
	status, err := client.CheckHealth(context.Background())
	if err != nil {
		t.Fatalf("unexpected health error: %v", err)
	}
	if !status.IsHealthy {
		t.Errorf("expected healthy status, got %+v", status)
	}
}

func TestClient_AuthMissingFile(t *testing.T) {
	client := tg.New("", 0)
	client.SessionPath = "/nonexistent/path/telegram.session"

	err := client.Auth(context.Background())
	if err == nil {
		t.Error("expected error for nonexistent session path, got nil")
	}
}
