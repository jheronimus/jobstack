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
