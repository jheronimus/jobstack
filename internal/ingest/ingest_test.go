package ingest_test

import (
	"reflect"
	"testing"

	"jobstack/internal/ingest"
)

func TestParseQueriesJSONArray(t *testing.T) {
	got := ingest.ParseQueries(`["product manager", "маркетолог"]`)
	want := []string{"product manager", "маркетолог"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesNewlineSeparated(t *testing.T) {
	got := ingest.ParseQueries("product manager\nмаркетолог\n\nCPO")
	want := []string{"product manager", "маркетолог", "CPO"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesCommaSeparated(t *testing.T) {
	got := ingest.ParseQueries("product manager, маркетолог")
	want := []string{"product manager", "маркетолог"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesEmpty(t *testing.T) {
	if got := ingest.ParseQueries(""); got != nil {
		t.Errorf("expected nil for empty input, got %v", got)
	}
}
