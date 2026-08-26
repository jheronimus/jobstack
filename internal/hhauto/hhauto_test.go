package hhauto_test

import (
	"context"
	"testing"

	"jobstack/internal/db"
	"jobstack/internal/hhauto"
)

func TestRaiseWithoutCookiesReturnsNil(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	a := hhauto.New(st)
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

	a := hhauto.New(st)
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

	a := hhauto.New(st)
	status := a.CheckSessionStatus(ctx)
	if status.HasCookies {
		t.Error("expected HasCookies=false when cookies not set")
	}
	if status.IsAuthorized {
		t.Error("expected IsAuthorized=false when cookies not set")
	}
}

func TestCheckSessionStatus_WithInvalidCookies(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	_ = st.SetSetting(ctx, "hh_cookies", "hhtoken=invalid")
	a := hhauto.New(st)
	status := a.CheckSessionStatus(ctx)
	if !status.HasCookies {
		t.Error("expected HasCookies=true when cookies configured")
	}
	if status.IsAuthorized {
		t.Error("expected IsAuthorized=false for fake/invalid cookies")
	}
}

