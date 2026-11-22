package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestJobSerialization(t *testing.T) {
	job := Job{
		AdsID:       "hh:12345",
		Title:       "Product Manager",
		Employer:    "Acme",
		Location:    "Moscow",
		WorkMode:    "remote",
		Salary:      "300 000 ₽",
		FitReason:   "Matches criteria",
		Body:        "Job description",
		HHID:        "12345",
	}

	data, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	var parsed Job
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if parsed.AdsID != job.AdsID || parsed.Title != job.Title || parsed.Salary != job.Salary {
		t.Errorf("mismatch in deserialized job: %+v", parsed)
	}
}

func TestDigestSerialization(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	d := Digest{
		ID:         42,
		DigestText: "<b>Digest</b>",
		Status:     "delivered",
		CreatedAt:  now,
	}

	data, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	var parsed Digest
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if parsed.ID != d.ID || parsed.DigestText != d.DigestText || parsed.Status != d.Status {
		t.Errorf("mismatch in deserialized digest: %+v", parsed)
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

func TestResolveChannelIDs(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()
	if err := st.SaveChannelMetadata(ctx, 1569206432, "theyseeku", "Finder.work"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}

	if ids, err := ResolveChannelIDs(ctx, st, ""); err != nil || ids != nil {
		t.Fatalf("ResolveChannelIDs(\"\") = (%v, %v), want (nil, nil)", ids, err)
	}

	ids, err := ResolveChannelIDs(ctx, st, "123, @theyseeku, 456")
	if err != nil {
		t.Fatalf("ResolveChannelIDs failed: %v", err)
	}
	want := []int64{123, 1569206432, 456}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("ResolveChannelIDs = %v, want %v", ids, want)
	}

	if _, err := ResolveChannelIDs(ctx, st, "@no_such_channel"); err == nil {
		t.Fatal("ResolveChannelIDs(unknown) should fail")
	}
}

func TestBuildRootCmd(t *testing.T) {
	cmd := buildRootCmd()
	if cmd == nil {
		t.Fatal("expected buildRootCmd to return non-nil")
	}
	// Verify commands tree
	expectedSubcommands := []string{"daemon", "version", "status", "get", "fix", "add", "leave"}
	found := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		found[sub.Name()] = true
	}
	for _, exp := range expectedSubcommands {
		if !found[exp] {
			t.Errorf("expected subcommand %q not found", exp)
		}
	}
}
