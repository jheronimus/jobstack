package hh_test

import (
	"context"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/hh"
)

func TestRaiseWithoutCookiesReturnsNil(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hh.New(st)
	res, err := a.Raise(ctx)
	if err != nil {
		t.Fatalf("Raise returned unexpected error: %v", err)
	}
	if res != nil {
		t.Errorf("expected nil result without cookies, got %+v", res)
	}
}

func TestRefreshWithoutCookiesReturnsNil(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hh.New(st)
	res, err := a.Refresh(ctx, 1)
	if err != nil {
		t.Fatalf("Refresh returned unexpected error: %v", err)
	}
	if res != nil {
		t.Errorf("expected nil result without cookies, got %+v", res)
	}
}

func TestCheckSessionStatus_NoCookies(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hh.New(st)
	status := a.CheckSessionStatus(ctx)
	if status.HasCookies {
		t.Error("expected HasCookies=false when cookies not set")
	}
	if status.IsAuthorized {
		t.Error("expected IsAuthorized=false when cookies not set")
	}
}
