package fetch_test

import (
	"reflect"
	"testing"

	"jobstack/internal/fetch"
)

func TestParseQueriesJSONArray(t *testing.T) {
	got := fetch.ParseQueries(`["product manager", "маркетолог"]`)
	want := []string{"product manager", "маркетолог"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesNewlineSeparated(t *testing.T) {
	got := fetch.ParseQueries("product manager\nмаркетолог\n\nCPO")
	want := []string{"product manager", "маркетолог", "CPO"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesCommaSeparated(t *testing.T) {
	got := fetch.ParseQueries("product manager, маркетолог")
	want := []string{"product manager", "маркетолог"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

func TestParseQueriesEmpty(t *testing.T) {
	if got := fetch.ParseQueries(""); got != nil {
		t.Errorf("expected nil for empty input, got %v", got)
	}
}
