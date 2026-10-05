package llm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/llm"
)

func TestCheckHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	ctx := context.Background()

	// Healthy
	status := llm.CheckHealth(ctx, server.URL)
	if !status.IsHealthy {
		t.Fatalf("expected healthy, got: %v", status)
	}

	// Down
	statusDown := llm.CheckHealth(ctx, "http://127.0.0.1:54321")
	if statusDown.IsHealthy {
		t.Fatal("expected unhealthy for non-existent server")
	}
}
