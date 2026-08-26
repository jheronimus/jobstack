package llm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

type testResult struct {
	Items []struct {
		Title string `json:"title"`
	} `json:"items"`
}

func TestCallJSONDecodesIntoEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"items\":[{\"title\":\"Lead PM\"}]}"}}]}`))
	}))
	defer srv.Close()

	providers := []db.Provider{{
		Name:     "mock",
		Endpoint: srv.URL,
		Model:    "m",
		APIKey:   "k",
	}}

	var res testResult
	if err := llm.CallJSON(context.Background(), providers, "sys", "user", &res); err != nil {
		t.Fatalf("CallJSON failed: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "Lead PM" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestCallJSONStripsCodeFences(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"```json\\n{\\\"items\\\":[{\\\"title\\\":\\\"X\\\"}]}\\n```\"}}]}"))
	}))
	defer srv.Close()

	providers := []db.Provider{{Name: "mock", Endpoint: srv.URL, Model: "m"}}

	var res testResult
	if err := llm.CallJSON(context.Background(), providers, "sys", "user", &res); err != nil {
		t.Fatalf("CallJSON failed: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "X" {
		t.Fatalf("unexpected result after fence strip: %+v", res)
	}
}

func TestCallJSONFailsOverToNextProvider(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	defer bad.Close()

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"items\":[]}"}}]}`))
	}))
	defer good.Close()

	providers := []db.Provider{
		{Name: "bad", Endpoint: bad.URL, Model: "m"},
		{Name: "good", Endpoint: good.URL, Model: "m"},
	}

	var res testResult
	if err := llm.CallJSON(context.Background(), providers, "sys", "user", &res); err != nil {
		t.Fatalf("CallJSON failed to fail over: %v", err)
	}
}

func TestCallJSONAllProvidersFail(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	providers := []db.Provider{{Name: "bad", Endpoint: bad.URL, Model: "m"}}

	if err := llm.CallJSON(context.Background(), providers, "sys", "user", &testResult{}); err == nil {
		t.Fatal("expected error when all providers fail")
	}
}

func TestCallJSONNoProviders(t *testing.T) {
	if err := llm.CallJSON(context.Background(), nil, "sys", "user", &testResult{}); err == nil {
		t.Fatal("expected error when no providers configured")
	}
}

func TestCheckHealth_ModelFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("expected GET /models, got: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"deepseek-v4-flash"}]}`))
	}))
	defer srv.Close()

	p := db.Provider{
		Name:     "Test",
		Endpoint: srv.URL + "/chat/completions",
		Model:    "deepseek-v4-flash",
		APIKey:   "sk-test",
	}

	status := llm.CheckHealth(context.Background(), p)
	if !status.IsConfigured || !status.IsHealthy {
		t.Fatalf("expected healthy status, got: %+v", status)
	}
}

func TestCheckHealth_ModelNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"deepseek-v4-flash"}]}`))
	}))
	defer srv.Close()

	p := db.Provider{
		Name:     "Test",
		Endpoint: srv.URL,
		Model:    "ox-alpha-free",
	}

	status := llm.CheckHealth(context.Background(), p)
	if !status.IsConfigured {
		t.Error("expected configured=true")
	}
	if status.IsHealthy {
		t.Error("expected healthy=false when model is missing")
	}
}

func TestCheckHealth_ProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"Invalid API key"}`))
	}))
	defer srv.Close()

	p := db.Provider{
		Name:     "Test",
		Endpoint: srv.URL,
		Model:    "m",
	}

	status := llm.CheckHealth(context.Background(), p)
	if status.IsHealthy {
		t.Error("expected healthy=false on 401 Unauthorized")
	}
}

func TestCheckHealth_NotConfigured(t *testing.T) {
	p := db.Provider{}
	status := llm.CheckHealth(context.Background(), p)
	if status.IsConfigured || status.IsHealthy {
		t.Errorf("expected not configured, got: %+v", status)
	}
}

