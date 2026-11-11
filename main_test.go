package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestJobsFlagValue(t *testing.T) {
	var f jobsFlagValue
	if f.limit != 0 || f.set {
		t.Fatalf("expected initial f.limit=0, f.set=false")
	}
	if !f.IsBoolFlag() {
		t.Errorf("expected IsBoolFlag=true")
	}

	if err := f.Set("true"); err != nil {
		t.Fatalf("f.Set('true') error: %v", err)
	}
	if !f.set || f.limit != 50 {
		t.Errorf("expected set=true, limit=50, got set=%v, limit=%d", f.set, f.limit)
	}

	if err := f.Set("25"); err != nil {
		t.Fatalf("f.Set('25') error: %v", err)
	}
	if f.limit != 25 {
		t.Errorf("expected limit=25, got %d", f.limit)
	}

	if err := f.Set("invalid"); err == nil {
		t.Errorf("expected error for invalid int")
	}
}

func TestCLIItemSerialization(t *testing.T) {
	item := JobCLIItem{
		ID:          "hh:12345",
		Title:       "Product Manager",
		Company:     "Acme",
		Location:    "Moscow",
		WorkMode:    "remote",
		Salary:      "300 000 ₽",
		URL:         "https://hh.ru/vacancy/12345",
		SourceTGURL: "https://t.me/jobs/1",
		FitReason:   "Matches criteria",
		Description: "Job description",
	}

	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	var parsed JobCLIItem
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if parsed.ID != item.ID || parsed.Title != item.Title || parsed.Salary != item.Salary {
		t.Errorf("mismatch in deserialized item: %+v", parsed)
	}
}

func TestDigestCLISerialization(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	item := DigestCLIItem{
		ID:        42,
		Text:      "<b>Digest</b>",
		Status:    "delivered",
		CreatedAt: now,
	}

	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	var parsed DigestCLIItem
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if parsed.ID != item.ID || parsed.Text != item.Text || parsed.Status != item.Status {
		t.Errorf("mismatch in deserialized item: %+v", parsed)
	}
}

func TestPrintStatus(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "jobstack.db")

	ctx := context.Background()
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := st.InitSchema(ctx); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	_ = st.Close()

	// Should not panic
	printStatus(tmpDir)
}
