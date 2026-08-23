package db_test

import (
	"context"
	"testing"
	"time"

	"jobstack/internal/db"
)

func setupTestStore(t *testing.T) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSaveRawAds_InsertAndDedup(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	ads := []db.RawAd{
		{
			ID:          "tg:1001:10",
			Fingerprint: "fp_hash_1",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"Senior Growth Lead"}`,
			PublishedAt: now.Add(-5 * time.Minute),
		},
		{
			ID:          "hh:2002",
			Fingerprint: "fp_hash_2",
			Source:      "headhunter",
			Category:    "product manager remote",
			Payload:     `{"name":"Head of Product"}`,
			PublishedAt: now,
		},
	}

	// 1. Initial insert
	inserted, err := st.SaveRawAds(ctx, ads)
	if err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}
	if inserted != 2 {
		t.Errorf("expected 2 inserted rows, got %d", inserted)
	}

	// 2. Duplicate insert -> ignored
	dupInserted, err := st.SaveRawAds(ctx, ads)
	if err != nil {
		t.Fatalf("SaveRawAds duplicate insert failed: %v", err)
	}
	if dupInserted != 0 {
		t.Errorf("expected 0 inserted for duplicates, got %d", dupInserted)
	}

	// 3. Verify category and fields stored correctly
	fetched, err := st.GetRawAd(ctx, "tg:1001:10")
	if err != nil || fetched == nil {
		t.Fatalf("GetRawAd failed: %v", err)
	}
	if fetched.Category != "marketing" {
		t.Errorf("expected category 'marketing', got %q", fetched.Category)
	}
	if fetched.Source != "telegram" {
		t.Errorf("expected source 'telegram', got %q", fetched.Source)
	}
}

func TestSaveRawAds_FingerprintLookup(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	ad := db.RawAd{
		ID:          "tg:1001:55",
		Fingerprint: "fp_hash_unique_123",
		Source:      "telegram",
		Category:    "management",
		Payload:     `{"text":"VP of Marketing needed"}`,
		PublishedAt: now,
	}

	if _, err := st.SaveRawAds(ctx, []db.RawAd{ad}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	// Lookup by fingerprint
	found, err := st.GetAdByFingerprint(ctx, "fp_hash_unique_123")
	if err != nil || found == nil {
		t.Fatalf("GetAdByFingerprint failed: %v", err)
	}
	if found.ID != "tg:1001:55" || found.Category != "management" {
		t.Errorf("unexpected ad by fingerprint: %+v", found)
	}

	// Non-existent fingerprint
	notFound, err := st.GetAdByFingerprint(ctx, "non_existent_fp")
	if err != nil {
		t.Fatalf("GetAdByFingerprint unexpected error: %v", err)
	}
	if notFound != nil {
		t.Errorf("expected nil for unknown fingerprint, got %+v", notFound)
	}
}

func TestGetLatestMessageID_Checkpoint(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	ads := []db.RawAd{
		{
			ID:          "tg:1001:10",
			Fingerprint: "fp1",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"ad 1"}`,
			PublishedAt: now.Add(-10 * time.Minute),
		},
		{
			ID:          "tg:1001:42",
			Fingerprint: "fp2",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"ad 2"}`,
			PublishedAt: now.Add(-5 * time.Minute),
		},
		{
			ID:          "tg:1001:25",
			Fingerprint: "fp3",
			Source:      "telegram",
			Category:    "marketing",
			Payload:     `{"text":"ad 3"}`,
			PublishedAt: now.Add(-8 * time.Minute),
		},
		{
			ID:          "tg:2002:99",
			Fingerprint: "fp4",
			Source:      "telegram",
			Category:    "design",
			Payload:     `{"text":"other channel"}`,
			PublishedAt: now,
		},
	}

	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	// Channel 1001 highest message ID is 42
	latestID, err := st.GetLatestMessageID(ctx, 1001)
	if err != nil {
		t.Fatalf("GetLatestMessageID failed: %v", err)
	}
	if latestID != 42 {
		t.Errorf("expected latest message ID 42 for channel 1001, got %d", latestID)
	}

	// Unseen channel returns 0
	unseenID, err := st.GetLatestMessageID(ctx, 8888)
	if err != nil {
		t.Fatalf("GetLatestMessageID for unseen channel failed: %v", err)
	}
	if unseenID != 0 {
		t.Errorf("expected 0 for unseen channel, got %d", unseenID)
	}
}

func TestPendingRawAdsAndProcessing(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	ads := []db.RawAd{
		{
			ID:          "tg:1001:1",
			Fingerprint: "fp1",
			Source:      "telegram",
			Category:    "cat1",
			Payload:     "raw1",
			PublishedAt: now.Add(-2 * time.Minute),
		},
		{
			ID:          "tg:1001:2",
			Fingerprint: "fp2",
			Source:      "telegram",
			Category:    "cat2",
			Payload:     "raw2",
			PublishedAt: now.Add(-1 * time.Minute),
		},
	}

	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	pending, err := st.GetPendingRawAds(ctx, 10)
	if err != nil {
		t.Fatalf("GetPendingRawAds failed: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending ads, got %d", len(pending))
	}

	if err := st.MarkAdsProcessed(ctx, []string{"tg:1001:1"}); err != nil {
		t.Fatalf("MarkAdsProcessed failed: %v", err)
	}

	pendingAfter, err := st.GetPendingRawAds(ctx, 10)
	if err != nil {
		t.Fatalf("GetPendingRawAds after marking failed: %v", err)
	}
	if len(pendingAfter) != 1 || pendingAfter[0].ID != "tg:1001:2" {
		t.Fatalf("expected only tg:1001:2 pending, got %+v", pendingAfter)
	}
}

func TestScheduleTasks(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	// Fetch default initialized schedule item
	item, err := st.GetScheduleTask(ctx, "digest")
	if err != nil {
		t.Fatalf("GetScheduleTask failed: %v", err)
	}
	if item == nil {
		t.Fatal("expected digest schedule item to be present")
	}
	if item.LastRunAt != nil {
		t.Errorf("expected LastRunAt to be nil initially, got %v", item.LastRunAt)
	}

	// Update last run
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpdateScheduleLastRun(ctx, "digest", now); err != nil {
		t.Fatalf("UpdateScheduleLastRun failed: %v", err)
	}

	updated, err := st.GetScheduleTask(ctx, "digest")
	if err != nil || updated == nil {
		t.Fatalf("GetScheduleTask after update failed: %v", err)
	}
	if updated.LastRunAt == nil || !updated.LastRunAt.Equal(now) {
		t.Errorf("expected LastRunAt %v, got %v", now, updated.LastRunAt)
	}
}

func TestGetJobsSince(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)

	// Save raw ads with different published/processed times
	ads := []db.RawAd{
		{
			ID:          "hh:100",
			Fingerprint: "fp100",
			Source:      "headhunter",
			Payload:     "raw",
			PublishedAt: now.Add(-3 * time.Hour),
		},
		{
			ID:          "hh:200",
			Fingerprint: "fp200",
			Source:      "headhunter",
			Payload:     "raw",
			PublishedAt: now.Add(-1 * time.Hour),
		},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	jobs := []db.Job{
		{
			AdsID:    "hh:100",
			Title:    "Old Job",
			Employer: "Old Co",
			Body:     "Old desc",
		},
		{
			AdsID:    "hh:200",
			Title:    "Recent Job",
			Employer: "New Co",
			Body:     "Recent desc",
		},
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}

	// 1. Query since 2 hours ago -> should only return hh:200
	since := now.Add(-2 * time.Hour)
	recentJobs, err := st.GetJobsSince(ctx, &since, 10)
	if err != nil {
		t.Fatalf("GetJobsSince failed: %v", err)
	}
	if len(recentJobs) != 1 || recentJobs[0].AdsID != "hh:200" {
		t.Fatalf("expected 1 recent job hh:200, got %+v", recentJobs)
	}

	// 2. Query with nil since -> returns all ordered by published_at
	allJobs, err := st.GetJobsSince(ctx, nil, 10)
	if err != nil {
		t.Fatalf("GetJobsSince with nil since failed: %v", err)
	}
	if len(allJobs) != 2 {
		t.Fatalf("expected 2 jobs, got %d", len(allJobs))
	}
}

