package db_test

import (
	"context"
	"testing"
	"time"

	"jobstack/internal/db"
)

func TestLeaderboardVerdict_Upsert(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)

	// FK requires the ad to exist.
	if _, err := st.SaveRawAds(ctx, []db.RawAd{
		{ID: "hh:9001", Fingerprint: "fp9001", Source: "headhunter", Payload: "{}", PublishedAt: now},
	}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	if err := st.AddVerdict(ctx, db.LeaderboardVerdict{AdsID: "hh:9001", Verdict: true, ReviewedAt: now}); err != nil {
		t.Fatalf("AddVerdict failed: %v", err)
	}

	got, err := st.GetLeaderboardVerdict(ctx, "hh:9001")
	if err != nil || got == nil {
		t.Fatalf("GetLeaderboardVerdict failed: %v", err)
	}
	if !got.Verdict {
		t.Errorf("expected verdict true, got false")
	}

	// Upsert flips the verdict without creating a second row.
	later := now.Add(time.Minute)
	if err := st.AddVerdict(ctx, db.LeaderboardVerdict{AdsID: "hh:9001", Verdict: false, ReviewedAt: later}); err != nil {
		t.Fatalf("AddVerdict upsert failed: %v", err)
	}
	got, err = st.GetLeaderboardVerdict(ctx, "hh:9001")
	if err != nil || got == nil {
		t.Fatalf("GetLeaderboardVerdict after upsert failed: %v", err)
	}
	if got.Verdict {
		t.Errorf("expected verdict false after upsert, got true")
	}
	if !got.ReviewedAt.Equal(later) {
		t.Errorf("expected reviewed_at %v, got %v", later, got.ReviewedAt)
	}

	// Unknown ad -> nil.
	missing, err := st.GetLeaderboardVerdict(ctx, "hh:9999")
	if err != nil || missing != nil {
		t.Fatalf("expected nil for unknown ad, got %v (err: %v)", missing, err)
	}
}

func TestReportBug_Upsert(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveRawAds(ctx, []db.RawAd{
		{ID: "tg:101:77", Fingerprint: "fp77", Source: "telegram", Payload: "{}", PublishedAt: now},
	}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	if err := st.ReportBug(ctx, db.BugReport{AdsID: "tg:101:77", Note: "salary lost", FiledAt: now}); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	got, err := st.BugReportByAdsID(ctx, "tg:101:77")
	if err != nil || got == nil {
		t.Fatalf("BugReportByAdsID failed: %v", err)
	}
	if got.Note != "salary lost" {
		t.Errorf("expected note 'salary lost', got %q", got.Note)
	}

	// Upsert replaces the note.
	later := now.Add(2 * time.Minute)
	if err := st.ReportBug(ctx, db.BugReport{AdsID: "tg:101:77", Note: "also bad formatting", FiledAt: later}); err != nil {
		t.Fatalf("ReportBug upsert failed: %v", err)
	}
	got, _ = st.BugReportByAdsID(ctx, "tg:101:77")
	if got.Note != "also bad formatting" {
		t.Errorf("expected updated note, got %q", got.Note)
	}
}

func TestBug_PrunedWithAd(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveRawAds(ctx, []db.RawAd{
		{ID: "tg:101:78", Fingerprint: "fp78", Source: "telegram", Payload: "{}", PublishedAt: now.Add(-48 * time.Hour)},
	}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}
	if err := st.ReportBug(ctx, db.BugReport{AdsID: "tg:101:78", Note: "nope", FiledAt: now}); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	cutoff := now.Add(-24 * time.Hour)
	pruned, err := st.PruneOldAds(ctx, cutoff)
	if err != nil {
		t.Fatalf("PruneOldAds failed: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned ad, got %d", pruned)
	}
	// ON DELETE CASCADE removes the bug row too.
	gone, err := st.BugReportByAdsID(ctx, "tg:101:78")
	if err != nil || gone != nil {
		t.Fatalf("expected bug row cascaded away, got %v (err: %v)", gone, err)
	}
}

// setupServableFixture creates n fresh processed Telegram ads+normalized jobs
// plus one processed HeadHunter ad+job that must never be served. Returns the
// Telegram ads IDs.
func setupServableFixture(t *testing.T, st *db.Store, n int) []string {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	ads := make([]db.RawAd, 0, n+1)
	jobs := make([]db.Job, 0, n+1)
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := "tg:servable:" + string(rune('a'+i))
		ids = append(ids, id)
		ads = append(ads, db.RawAd{
			ID: id, Fingerprint: "fp:" + id, Source: "telegram",
			Payload: "{}", PublishedAt: now,
		})
		jobs = append(jobs, db.Job{AdsID: id, Title: "Job " + id, Employer: "Co", Body: "body"})
	}
	ads = append(ads, db.RawAd{
		ID: "hh:servable:sidecar", Fingerprint: "fp:hh", Source: "headhunter",
		Payload: "{}", PublishedAt: now,
	})
	jobs = append(jobs, db.Job{AdsID: "hh:servable:sidecar", Title: "HH Job", Employer: "Co", Body: "raw"})
	allIDs := append(append([]string{}, ids...), "hh:servable:sidecar")
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}
	if err := st.MarkAdsProcessed(ctx, allIDs); err != nil {
		t.Fatalf("MarkAdsProcessed failed: %v", err)
	}
	if _, err := st.SaveJobs(ctx, jobs); err != nil {
		t.Fatalf("SaveJobs failed: %v", err)
	}
	return ids
}

func TestGetServableJobs_ExcludesReviewedAndUnprocessed(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-3 * time.Hour)

	ids := setupServableFixture(t, st, 4)

	// tg:...:a => verdict (match), tg:...:b => bug: both should disappear.
	if err := st.AddVerdict(ctx, db.LeaderboardVerdict{AdsID: ids[0], Verdict: true, ReviewedAt: now}); err != nil {
		t.Fatalf("AddVerdict failed: %v", err)
	}
	if err := st.ReportBug(ctx, db.BugReport{AdsID: ids[1], Note: "salary missing", FiledAt: now}); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	// An ad that was never processed must not appear even if it has a job row.
	if _, err := st.SaveRawAds(ctx, []db.RawAd{
		{ID: "tg:rawonly", Fingerprint: "fp:rawonly", Source: "telegram", Payload: "{}", PublishedAt: now},
	}); err != nil {
		t.Fatalf("SaveRawAds rawonly failed: %v", err)
	}
	if _, err := st.SaveJobs(ctx, []db.Job{{AdsID: "tg:rawonly", Title: "RawOnly", Employer: "Co", Body: "b"}}); err != nil {
		t.Fatalf("SaveJobs rawonly failed: %v", err)
	}

	candidates, err := st.GetServableJobs(ctx, since, 100)
	if err != nil {
		t.Fatalf("GetServableJobs failed: %v", err)
	}

	want := map[string]bool{ids[2]: true, ids[3]: true}
	if len(candidates) != len(want) {
		t.Fatalf("expected %d candidates, got %d: %+v", len(want), len(candidates), candidates)
	}
	for _, c := range candidates {
		if !want[c.AdsID] {
			t.Errorf("unexpected candidate %q", c.AdsID)
		}
		delete(want, c.AdsID)
	}
	if len(want) != 0 {
		t.Errorf("missing candidates %v", want)
	}

	// Count matches what GetServableJobs returned.
	remaining, err := st.CountServableJobs(ctx, since)
	if err != nil {
		t.Fatalf("CountServableJobs failed: %v", err)
	}
	if remaining != 2 {
		t.Errorf("expected 2 remaining, got %d", remaining)
	}
}

func TestGetServableJobs_ProcessedWindow(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	ids := setupServableFixture(t, st, 2)

	// A since far in the future excludes everything processed today.
	futureSince := now.Add(24 * time.Hour)
	candidates, err := st.GetServableJobs(ctx, futureSince, 10)
	if err != nil {
		t.Fatalf("GetServableJobs future since failed: %v", err)
	}
	if len(candidates) != 0 {
		t.Errorf("expected 0 candidates with future since, got %d", len(candidates))
	}

	// A since far in the past includes both.
	pastSince := now.Add(-7 * 24 * time.Hour)
	candidates, err = st.GetServableJobs(ctx, pastSince, 10)
	if err != nil {
		t.Fatalf("GetServableJobs past since failed: %v", err)
	}
	if len(candidates) != 2 {
		t.Errorf("expected 2 candidates with past since, got %d", len(candidates))
	}

	// Marking one as processed earlier via a verdict removes it from count.
	if err := st.AddVerdict(ctx, db.LeaderboardVerdict{AdsID: ids[0], Verdict: false, ReviewedAt: now}); err != nil {
		t.Fatalf("AddVerdict failed: %v", err)
	}
	remaining, err := st.CountServableJobs(ctx, now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatalf("CountServableJobs failed: %v", err)
	}
	if remaining != 1 {
		t.Errorf("expected 1 remaining, got %d", remaining)
	}
}
