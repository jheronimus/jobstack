package hh_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/hh"
)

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

func TestCleanHTML(t *testing.T) {
	input := `<p>Ищем <b>Product Lead</b> &amp; Growth</p><br/>`
	expected := `Ищем Product Lead & Growth`
	got := hh.CleanHTML(input)
	if got != expected {
		t.Errorf("CleanHTML(%q) = %q; want %q", input, got, expected)
	}

	listInput := `<p>Обязанности:</p><ul><li>Разработка стратегии</li><li>Аналитика</li></ul>`
	listExpected := "Обязанности:\n• Разработка стратегии\n• Аналитика"
	listGot := hh.CleanHTML(listInput)
	if listGot != listExpected {
		t.Errorf("CleanHTML list = %q; want %q", listGot, listExpected)
	}
}

func TestEngine_EmptySearch(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div data-qa="vacancy-serp__results"></div></body></html>`))
	}))
	defer srv.Close()

	st := setupTestStore(t, "http://127.0.0.1:9999")
	_ = st.SetSetting(ctx, "hh_queries", "nonexistent_role_12345")

	eng := hh.NewEngine(st)
	n, err := eng.Run(ctx, 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 vacancies saved, got %d", n)
	}
}

func TestParseQueries(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name:     "empty",
			input:    "   ",
			expected: nil,
		},
		{
			name:     "comma separated",
			input:    "product manager, маркетолог, руководитель",
			expected: []string{"product manager", "маркетолог", "руководитель"},
		},
		{
			name:     "json array",
			input:    `["product manager", "product owner", "руководитель контента"]`,
			expected: []string{"product manager", "product owner", "руководитель контента"},
		},
		{
			name:     "comma with quotes or brackets fallback",
			input:    `["product manager", "lead"]`,
			expected: []string{"product manager", "lead"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hh.ParseQueries(tt.input)
			if len(got) != len(tt.expected) {
				t.Fatalf("ParseQueries(%q) returned %d items, want %d: %v", tt.input, len(got), len(tt.expected), got)
			}
			for i := range got {
				if got[i] != tt.expected[i] {
					t.Errorf("item %d = %q; want %q", i, got[i], tt.expected[i])
				}
			}
		})
	}
}
