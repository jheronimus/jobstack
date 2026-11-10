package db_test

import (
	"jobstack/internal/model"
	"context"
	"path/filepath"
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
	ads := []model.RawAd{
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
	ad := model.RawAd{
		ID:          "tg:1001:55",
		Fingerprint: "fp_hash_unique_123",
		Source:      "telegram",
		Category:    "management",
		Payload:     `{"text":"VP of Marketing needed"}`,
		PublishedAt: now,
	}

	if _, err := st.SaveRawAds(ctx, []model.RawAd{ad}); err != nil {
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
	ads := []model.RawAd{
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
	ads := []model.RawAd{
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

func TestGetAndResetRawAdsBetween(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC()
	t1 := now.Add(-3 * time.Hour)
	t2 := now.Add(-2 * time.Hour)
	t3 := now.Add(-1 * time.Hour)

	ads := []model.RawAd{
		{ID: "tg:1", Source: "telegram", Category: "channel", Payload: `{"id":"tg:1"}`, PublishedAt: t1, ProcessedAt: &t1},
		{ID: "tg:2", Source: "telegram", Category: "channel", Payload: `{"id":"tg:2"}`, PublishedAt: t2, ProcessedAt: &t2},
		{ID: "tg:3", Source: "telegram", Category: "channel", Payload: `{"id":"tg:3"}`, PublishedAt: t3, ProcessedAt: &t3},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	// Create job for tg:2
	err := st.SaveRankedJob(ctx, model.Job{
		AdsID:    "tg:2",
		Title:    "PM",
		Employer: "Acme",
	})
	if err != nil {
		t.Fatalf("SaveRankedJob failed: %v", err)
	}

	between, err := st.GetRawAdsBetween(ctx, t1.Add(-time.Minute), t2.Add(time.Minute), "telegram")
	if err != nil {
		t.Fatalf("GetRawAdsBetween failed: %v", err)
	}
	if len(between) != 2 {
		t.Fatalf("expected 2 ads, got %d", len(between))
	}

	// Reset ads between t1 and t2
	if err := st.ResetRawAdsBetween(ctx, t1.Add(-time.Minute), t2.Add(time.Minute), "telegram"); err != nil {
		t.Fatalf("ResetRawAdsBetween failed: %v", err)
	}

	// Verify job for tg:2 is deleted
	j, _ := st.GetJobByAdsID(ctx, "tg:2")
	if j != nil {
		t.Fatalf("expected job tg:2 to be deleted, got %+v", j)
	}

	// Verify ad tg:2 has nil processed_at
	ad2, _ := st.GetRawAd(ctx, "tg:2")
	if ad2 == nil || ad2.ProcessedAt != nil {
		t.Fatalf("expected ad2 to have nil processed_at, got %+v", ad2)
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
	ads := []model.RawAd{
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

	jobs := []model.Job{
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

func TestSaveJobRankingsAndUnranked(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)

	ads := []model.RawAd{
		{
			ID:          "hh:501",
			Fingerprint: "fp501",
			Source:      "headhunter",
			Payload:     "raw",
			PublishedAt: now,
		},
		{
			ID:          "hh:502",
			Fingerprint: "fp502",
			Source:      "headhunter",
			Payload:     "raw",
			PublishedAt: now,
		},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	jobs := []model.Job{
		{
			AdsID:    "hh:501",
			Title:    "Lead PM",
			Employer: "Acme",
			Body:     "Lead product team",
		},
		{
			AdsID:    "hh:502",
			Title:    "Junior Copywriter",
			Employer: "Blog",
			Body:     "Write posts",
		},
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}

	// Both should initially be unranked
	unrankedCount, err := st.CountUnrankedJobs(ctx)
	if err != nil {
		t.Fatalf("CountUnrankedJobs failed: %v", err)
	}
	if unrankedCount != 2 {
		t.Fatalf("expected 2 unranked jobs, got %d", unrankedCount)
	}

	unranked, err := st.GetUnrankedJobs(ctx, 10)
	if err != nil {
		t.Fatalf("GetUnrankedJobs failed: %v", err)
	}
	if len(unranked) != 2 {
		t.Fatalf("expected 2 unranked items, got %d", len(unranked))
	}

	// Save ranking for one job
	rankings := []model.JobRanking{
		{
			AdsID:     "hh:501",
			Score:     95,
			FitReason: "Great product leadership match",
			RankedAt:  now,
		},
	}
	if err := st.SaveJobRankings(ctx, rankings); err != nil {
		t.Fatalf("SaveJobRankings failed: %v", err)
	}

	// Now only 1 unranked job remains
	unrankedCountAfter, _ := st.CountUnrankedJobs(ctx)
	if unrankedCountAfter != 1 {
		t.Errorf("expected 1 unranked job after saving, got %d", unrankedCountAfter)
	}

	// Verify loaded job has score
	savedJob, err := st.GetJobByAdsID(ctx, "hh:501")
	if err != nil || savedJob == nil {
		t.Fatalf("GetJobByAdsID failed: %v", err)
	}
	if savedJob.Score == nil || *savedJob.Score != 95 {
		t.Errorf("expected score 95, got %v", savedJob.Score)
	}
	if savedJob.FitReason != "Great product leadership match" {
		t.Errorf("expected fit_reason 'Great product leadership match', got %q", savedJob.FitReason)
	}
}

func TestMigrationAndSourceResolving(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)

	// 1. Insert raw ads with explicit HHID and TGID
	ads := []model.RawAd{
		{
			ID:          "hh:778899",
			Fingerprint: "fp_hh_1",
			Source:      "headhunter",
			HHID:        "778899",
			Category:    "product",
			Payload:     "{}",
			PublishedAt: now,
		},
		{
			ID:          "tg:-100123:555",
			Fingerprint: "fp_tg_1",
			Source:      "telegram",
			TGID:        "-100123:555",
			Category:    "marketing",
			Payload:     "{}",
			PublishedAt: now,
		},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	// 2. Insert jobs referencing these ads
	jobs := []model.Job{
		{
			AdsID:    "hh:778899",
			Title:    "Product Manager",
			Employer: "Acme HH",
			Body:     "Description HH",
		},
		{
			AdsID:    "tg:-100123:555",
			Title:    "Marketing Lead",
			Employer: "Agency TG",
			Body:     "Description TG",
		},
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}

	// 3. Verify GetJobByAdsID joins with ads and resolves HHID/TGID and URLs
	hhJob, err := st.GetJobByAdsID(ctx, "hh:778899")
	if err != nil || hhJob == nil {
		t.Fatalf("GetJobByAdsID hh:778899 failed: %v", err)
	}
	if hhJob.HHID != "778899" {
		t.Errorf("expected HHID '778899', got %q", hhJob.HHID)
	}
	if hhJob.PrimaryURL() != "https://hh.ru/vacancy/778899" {
		t.Errorf("expected PrimaryURL 'https://hh.ru/vacancy/778899', got %q", hhJob.PrimaryURL())
	}
	if hhJob.SecondaryTGURL() != "" {
		t.Errorf("expected empty SecondaryTGURL, got %q", hhJob.SecondaryTGURL())
	}

	tgJob, err := st.GetJobByAdsID(ctx, "tg:-100123:555")
	if err != nil || tgJob == nil {
		t.Fatalf("GetJobByAdsID tg:-100123:555 failed: %v", err)
	}
	if tgJob.TGID != "-100123:555" {
		t.Errorf("expected TGID '-100123:555', got %q", tgJob.TGID)
	}
	if tgJob.PrimaryURL() != "https://t.me/c/123/555" {
		t.Errorf("expected PrimaryURL 'https://t.me/c/123/555', got %q", tgJob.PrimaryURL())
	}

	// 4. Test linking TGID to HH ad (Merge)
	if err := st.AttachTGIDToHHAd(ctx, "778899", "-100999:888"); err != nil {
		t.Fatalf("AttachTGIDToHHAd failed: %v", err)
	}

	mergedJob, err := st.GetJobByAdsID(ctx, "hh:778899")
	if err != nil || mergedJob == nil {
		t.Fatalf("GetJobByAdsID after attach failed: %v", err)
	}
	if mergedJob.HHID != "778899" || mergedJob.TGID != "-100999:888" {
		t.Errorf("unexpected merged job fields: HHID=%q TGID=%q", mergedJob.HHID, mergedJob.TGID)
	}
	if mergedJob.PrimaryURL() != "https://hh.ru/vacancy/778899" {
		t.Errorf("expected PrimaryURL 'https://hh.ru/vacancy/778899', got %q", mergedJob.PrimaryURL())
	}
	if mergedJob.SecondaryTGURL() != "https://t.me/c/999/888" {
		t.Errorf("expected SecondaryTGURL 'https://t.me/c/999/888', got %q", mergedJob.SecondaryTGURL())
	}
}

func TestDeduplicateJobs_MergesAndDeletesDuplicates(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	// Create ads
	ads := []model.RawAd{
		{ID: "tg:1:1", Fingerprint: "fp1", Source: "telegram", PublishedAt: now.Add(-2 * time.Hour), Payload: "{}"},
		{ID: "tg:2:2", Fingerprint: "fp2", Source: "telegram", PublishedAt: now.Add(-1 * time.Hour), Payload: "{}"},
		{ID: "hh:303", Fingerprint: "fp3", Source: "headhunter", HHID: "303", PublishedAt: now, Payload: "{}"},
		{ID: "tg:4:4", Fingerprint: "fp4", Source: "telegram", PublishedAt: now, Payload: "{}"},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	score90 := 90
	jobs := []model.Job{
		{AdsID: "tg:1:1", Title: "Head of Content", Employer: "SmartSix", Body: "duties 1", Score: &score90},
		{AdsID: "tg:2:2", Title: "Head of Content", Employer: "SmartSix", Body: "duties 2"},
		{AdsID: "hh:303", Title: "Head of Content", Employer: "SmartSix", Body: "duties 3", HHID: "303"},
		{AdsID: "tg:4:4", Title: "Lead Product Manager", Employer: "VK", Body: "duties pm"},
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}

	deleted, err := st.DeduplicateJobs(ctx, 14)
	if err != nil {
		t.Fatalf("DeduplicateJobs failed: %v", err)
	}
	if deleted != 2 {
		t.Errorf("expected 2 deleted duplicates, got %d", deleted)
	}

	// Verify retained primary job (should be tg:1:1 because it has score 90)
	primary, err := st.GetJobByAdsID(ctx, "tg:1:1")
	if err != nil || primary == nil {
		t.Fatalf("expected primary job tg:1:1 retained, got %v", primary)
	}
	extraURLs := primary.ExtraURLList()
	if len(extraURLs) < 2 {
		t.Errorf("expected at least 2 extra URLs merged, got %v", extraURLs)
	}

	// Verify duplicates were deleted from jobs table
	dup1, _ := st.GetJobByAdsID(ctx, "tg:2:2")
	if dup1 != nil {
		t.Errorf("expected dup1 deleted from jobs, but found: %+v", dup1)
	}
	dup2, _ := st.GetJobByAdsID(ctx, "hh:303")
	if dup2 != nil {
		t.Errorf("expected dup2 deleted from jobs, but found: %+v", dup2)
	}

	// Distinct job tg:4:4 must remain
	distinct, _ := st.GetJobByAdsID(ctx, "tg:4:4")
	if distinct == nil {
		t.Errorf("expected distinct job tg:4:4 retained")
	}
}

func TestDigests_Lifecycle(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	// Initially no pending digest
	pending, err := st.GetPendingDigest(ctx)
	if err != nil {
		t.Fatalf("GetPendingDigest failed: %v", err)
	}
	if pending != nil {
		t.Fatalf("expected nil pending digest, got %+v", pending)
	}

	// Save pending digest
	id, err := st.SaveDigest(ctx, "Pending digest content", "pending_delivery")
	if err != nil {
		t.Fatalf("SaveDigest pending failed: %v", err)
	}
	if id <= 0 {
		t.Fatalf("expected positive ID, got %d", id)
	}

	pending, err = st.GetPendingDigest(ctx)
	if err != nil {
		t.Fatalf("GetPendingDigest failed: %v", err)
	}
	if pending == nil || pending.ID != id || pending.Status != "pending_delivery" {
		t.Fatalf("unexpected pending digest: %+v", pending)
	}

	// Update to delivered
	if err := st.UpdateDigestStatus(ctx, id, "delivered"); err != nil {
		t.Fatalf("UpdateDigestStatus failed: %v", err)
	}

	// Now no pending digest
	pending, err = st.GetPendingDigest(ctx)
	if err != nil {
		t.Fatalf("GetPendingDigest failed: %v", err)
	}
	if pending != nil {
		t.Fatalf("expected no pending digest after delivery, got %+v", pending)
	}

	// Verify by ID
	d, err := st.GetDigestByID(ctx, id)
	if err != nil {
		t.Fatalf("GetDigestByID failed: %v", err)
	}
	if d == nil || d.Status != "delivered" {
		t.Fatalf("expected delivered status, got %+v", d)
	}
}

func TestOpenReadOnly_ConcurrentWithWriter(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test_ro.db")

	// 1. Open writer store and initialize schema
	writerStore, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open writer failed: %v", err)
	}
	defer func() { _ = writerStore.Close() }()

	if err := writerStore.InitSchema(ctx); err != nil {
		t.Fatalf("InitSchema failed: %v", err)
	}

	// Insert test data
	if err := writerStore.SetSetting(ctx, "test_key", "test_value"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}

	// 2. Open read-only store concurrently
	roStore, err := db.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly failed: %v", err)
	}
	defer func() { _ = roStore.Close() }()

	// Verify read succeeds
	val, err := roStore.GetSetting(ctx, "test_key")
	if err != nil {
		t.Fatalf("GetSetting on read-only store failed: %v", err)
	}
	if val != "test_value" {
		t.Errorf("expected 'test_value', got %q", val)
	}

	// 3. Verify writer can write while read-only store is open
	if err := writerStore.SetSetting(ctx, "another_key", "another_val"); err != nil {
		t.Fatalf("SetSetting while RO open failed: %v", err)
	}

	// RO store reads newly committed data
	anotherVal, err := roStore.GetSetting(ctx, "another_key")
	if err != nil {
		t.Fatalf("GetSetting for newly committed data failed: %v", err)
	}
	if anotherVal != "another_val" {
		t.Errorf("expected 'another_val', got %q", anotherVal)
	}

	// 4. Writing through read-only store must fail
	if err := roStore.SetSetting(ctx, "ro_key", "ro_val"); err == nil {
		t.Fatal("expected write on read-only store to fail, but it succeeded")
	}
}

func TestInitSchema_ExplicitCall(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test_schema.db")

	store, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	// First InitSchema creates tables and seeds
	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("First InitSchema failed: %v", err)
	}

	// Second InitSchema is idempotent
	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("Second InitSchema failed: %v", err)
	}

	// Verify settings table seeded
	val, err := store.GetSetting(ctx, "schedule")
	if err != nil || val != "11:00" {
		t.Fatalf("expected default schedule '11:00', got %q (err: %v)", val, err)
	}
}

func TestChannelWatermarks_Roundtrip(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	ids, err := st.LastMessageIDs(ctx)
	if err != nil {
		t.Fatalf("LastMessageIDs on empty store: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("expected empty watermark map, got %v", ids)
	}

	if err := st.SaveLastMessageID(ctx, 1001, 500); err != nil {
		t.Fatalf("SaveLastMessageID: %v", err)
	}
	if err := st.SaveLastMessageID(ctx, 1002, 900); err != nil {
		t.Fatalf("SaveLastMessageID: %v", err)
	}
	if err := st.SaveLastMessageID(ctx, 1001, 650); err != nil {
		t.Fatalf("SaveLastMessageID upsert: %v", err)
	}

	ids, err = st.LastMessageIDs(ctx)
	if err != nil {
		t.Fatalf("LastMessageIDs: %v", err)
	}
	want := map[int64]int64{1001: 650, 1002: 900}
	if len(ids) != len(want) {
		t.Fatalf("watermark map = %v, want %v", ids, want)
	}
	for ch, id := range want {
		if ids[ch] != id {
			t.Fatalf("watermark for channel %d = %d, want %d", ch, ids[ch], id)
		}
	}
}

func TestParseDBTime(t *testing.T) {
	cases := []struct {
		input   string
		wantErr bool
		wantY   int
		wantM   time.Month
		wantD   int
		wantH   int
	}{
		{input: "2026-11-02 07:29:53", wantErr: false, wantY: 2026, wantM: 11, wantD: 2, wantH: 7},
		{input: "2026-11-02T07:29:53Z", wantErr: false, wantY: 2026, wantM: 11, wantD: 2, wantH: 7},
		{input: "2026-11-02T10:29:53+03:00", wantErr: false, wantY: 2026, wantM: 11, wantD: 2, wantH: 7},
		{input: "2026-11-02", wantErr: false, wantY: 2026, wantM: 11, wantD: 2, wantH: 0},
		{input: "invalid", wantErr: true},
		{input: "", wantErr: true},
	}

	for _, tc := range cases {
		got, err := db.ParseDBTime(tc.input)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseDBTime(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			continue
		}
		if !tc.wantErr {
			if got.Year() != tc.wantY || got.Month() != tc.wantM || got.Day() != tc.wantD || got.Hour() != tc.wantH {
				t.Errorf("ParseDBTime(%q) = %v, want year %d month %d day %d hour %d", tc.input, got, tc.wantY, tc.wantM, tc.wantD, tc.wantH)
			}
		}
	}
}

func TestGetDeliveredJobsHistory(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	sampleDigest := `<b><a href="https://hh.ru/vacancy/138742961">Руководитель группы контента (eCommerce) (85%)</a></b> (<a href="https://extra.com">Web</a>) · ООО "IT и e-com" · office
Description text

<b><a href="https://t.me/c/123/456">Шеф-редактор (80%)</a></b> · Медиа · remote
Another description`

	_, err := st.SaveDigest(ctx, sampleDigest, "delivered")
	if err != nil {
		t.Fatalf("SaveDigest failed: %v", err)
	}

	history, err := st.GetDeliveredJobsHistory(ctx, 14)
	if err != nil {
		t.Fatalf("GetDeliveredJobsHistory failed: %v", err)
	}

	// Verify URLs
	if !history["https://hh.ru/vacancy/138742961"] {
		t.Errorf("expected HH URL to be in history")
	}
	if !history["https://t.me/c/123/456"] {
		t.Errorf("expected TG URL to be in history")
	}

	// Verify HH IDs
	if !history["138742961"] || !history["hh:138742961"] {
		t.Errorf("expected HH vacancy ID to be in history")
	}

	// Verify normalized title + employer
	wantKey := model.CleanTextKey("Руководитель группы контента (eCommerce)") + "|" + model.CleanEmployerKey("ООО \"IT и e-com\"")
	if !history[wantKey] {
		t.Errorf("expected normalized title+employer key %q to be in history", wantKey)
	}
}

func TestChannelMetadata(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}

	// 1. Initially empty
	u, err := st.GetChannelUsername(ctx, 12345)
	if err != nil {
		t.Fatalf("GetChannelUsername: %v", err)
	}
	if u != "" {
		t.Errorf("expected empty username, got %q", u)
	}

	// 2. Save channel metadata
	if err := st.SaveChannelMetadata(ctx, 12345, "bestjobs", "Best Jobs Channel"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}

	u, err = st.GetChannelUsername(ctx, 12345)
	if err != nil {
		t.Fatalf("GetChannelUsername: %v", err)
	}
	if u != "bestjobs" {
		t.Errorf("expected 'bestjobs', got %q", u)
	}

	// 3. Watermark update preserves username
	if err := st.SaveLastMessageID(ctx, 12345, 999); err != nil {
		t.Fatalf("SaveLastMessageID failed: %v", err)
	}
	u, err = st.GetChannelUsername(ctx, 12345)
	if err != nil {
		t.Fatalf("GetChannelUsername: %v", err)
	}
	if u != "bestjobs" {
		t.Errorf("expected 'bestjobs' preserved after watermark update, got %q", u)
	}
}
