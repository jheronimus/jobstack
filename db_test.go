package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStore_LifecycleAndSettings(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	val, err := st.GetSetting(ctx, "schedule")
	if err != nil {
		t.Fatalf("GetSetting failed: %v", err)
	}
	if val != "11:00" {
		t.Fatalf("expected 11:00, got %s", val)
	}

	if err := st.SetSetting(ctx, "schedule", "12:30"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	val, _ = st.GetSetting(ctx, "schedule")
	if val != "12:30" {
		t.Fatalf("expected 12:30, got %s", val)
	}
}

func TestStore_RawAdsAndJobs(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	pubAt := time.Now().UTC()
	ads := []RawAd{
		{
			ID:          "hh:1001",
			Fingerprint: "fp1001",
			Source:      "hh",
			HHID:        "1001",
			Payload:     "Product Manager ad text",
			PublishedAt: pubAt,
		},
		{
			ID:          "tg:channel:50",
			Fingerprint: "fp50",
			Source:      "telegram",
			TGID:        "channel:50",
			Payload:     "Marketing lead ad text",
			PublishedAt: pubAt,
		},
	}

	saved, err := st.SaveRawAds(ctx, ads)
	if err != nil || saved != 2 {
		t.Fatalf("SaveRawAds failed: saved=%d, err=%v", saved, err)
	}

	pending, err := st.GetPendingRawAds(ctx, 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("GetPendingRawAds failed: len=%d, err=%v", len(pending), err)
	}

	count, err := st.CountPendingRawAds(ctx)
	if err != nil || count != 2 {
		t.Fatalf("CountPendingRawAds failed: count=%d, err=%v", count, err)
	}

	// Save Job
	job1 := Job{
		AdsID:       "hh:1001",
		Title:       "Product Manager",
		Employer:    "Yandex",
		Body:        "Do product work",
		Country:     "Россия",
		Town:        "Москва",
		WorkMode:    "hybrid",
		IsEligible:  true,
		EvaluatedAt: &pubAt,
	}
	if err := st.SaveJob(ctx, job1); err != nil {
		t.Fatalf("SaveJob failed: %v", err)
	}

	j, err := st.GetJobByAdsID(ctx, "hh:1001")
	if err != nil || j == nil {
		t.Fatalf("GetJobByAdsID failed: %v", err)
	}
	if !j.IsEligible || j.Town != "Москва" {
		t.Fatalf("unexpected job data: %+v", j)
	}

	evaluatedJobs, err := st.GetJobsEvaluatedSince(ctx, pubAt.Add(-time.Hour))
	if err != nil || len(evaluatedJobs) != 1 {
		t.Fatalf("GetJobsEvaluatedSince failed: len=%d, err=%v", len(evaluatedJobs), err)
	}

	eligible, err := st.GetEligibleJobs(ctx, 10)
	if err != nil || len(eligible) != 1 {
		t.Fatalf("GetEligibleJobs failed: len=%d, err=%v", len(eligible), err)
	}

	if err := st.MarkAdsProcessed(ctx, []string{"hh:1001", "tg:channel:50"}); err != nil {
		t.Fatalf("MarkAdsProcessed failed: %v", err)
	}
	if err := st.ResetLastNRawAds(ctx, 2); err != nil {
		t.Fatalf("ResetLastNRawAds failed: %v", err)
	}
	pendingAfter, err := st.GetPendingRawAds(ctx, 10)
	if err != nil || len(pendingAfter) != 2 {
		t.Fatalf("expected 2 pending ads after reset, got %d, err=%v", len(pendingAfter), err)
	}
	eligibleAfter, err := st.GetEligibleJobs(ctx, 10)
	if err != nil || len(eligibleAfter) != 0 {
		t.Fatalf("expected 0 eligible jobs after reset, got %d, err=%v", len(eligibleAfter), err)
	}
}

func TestStore_DigestsAndSchedule(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	dID, err := st.SaveDigest(ctx, "Daily digest sample", "delivered")
	if err != nil || dID == 0 {
		t.Fatalf("SaveDigest failed: %v", err)
	}

	lastD, err := st.GetLastDigest(ctx)
	if err != nil || lastD == nil {
		t.Fatalf("GetLastDigest failed: %v", err)
	}
	if lastD.DigestText != "Daily digest sample" {
		t.Fatalf("unexpected digest text: %s", lastD.DigestText)
	}

	since, until, err := st.GetLastDigestInterval(ctx)
	if err != nil {
		t.Fatalf("GetLastDigestInterval failed: %v", err)
	}
	if until.Sub(since) < 23*time.Hour || until.Sub(since) > 25*time.Hour {
		t.Fatalf("unexpected interval for single digest: %v to %v", since, until)
	}

	upcomingSince, err := st.GetUpcomingDigestSince(ctx)
	if err != nil {
		t.Fatalf("GetUpcomingDigestSince failed: %v", err)
	}
	if upcomingSince.IsZero() {
		t.Fatalf("expected non-zero upcomingSince")
	}

	// Schedule check
	sched, err := st.GetScheduleTask(ctx, "tg")
	if err != nil || sched == nil {
		t.Fatalf("GetScheduleTask failed: %v", err)
	}
	if sched.TaskName != "tg" || !sched.IsEnabled {
		t.Fatalf("unexpected schedule item: %+v", sched)
	}

	now := time.Now().UTC()
	if err := st.RecordTaskRun(ctx, "tg", now, "success", "processed 5 ads", 5); err != nil {
		t.Fatalf("RecordTaskRun failed: %v", err)
	}

	sched, _ = st.GetScheduleTask(ctx, "tg")
	if sched.LastStatus != "success" || sched.LastCount != 5 {
		t.Fatalf("unexpected task record: %+v", sched)
	}
}

func TestGetJobsBetweenChannels(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	pubAt := time.Now().UTC()
	ads := []RawAd{
		{ID: "tg:111:1", Fingerprint: "fp111", Source: "telegram", TGID: "111:1", Payload: "channel 111 ad", PublishedAt: pubAt},
		{ID: "tg:222:1", Fingerprint: "fp222", Source: "telegram", TGID: "222:1", Payload: "channel 222 ad", PublishedAt: pubAt},
	}
	if _, err := st.SaveRawAds(ctx, ads); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}
	for _, id := range []string{"tg:111:1", "tg:222:1"} {
		job := Job{AdsID: id, Title: "Marketing " + id, Body: "body", IsEligible: true}
		if err := st.SaveJob(ctx, job); err != nil {
			t.Fatalf("SaveJob(%s) failed: %v", id, err)
		}
	}

	got, err := st.GetJobsBetweenChannels(ctx, nil, nil, []int64{111}, 10)
	if err != nil {
		t.Fatalf("GetJobsBetweenChannels failed: %v", err)
	}
	if len(got) != 1 || got[0].AdsID != "tg:111:1" {
		t.Fatalf("expected only channel 111 job, got %v", got)
	}

	got, err = st.GetJobsBetweenChannels(ctx, nil, nil, []int64{111, 222}, 10)
	if err != nil {
		t.Fatalf("GetJobsBetweenChannels failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected both channel jobs, got %d", len(got))
	}

	got, err = st.GetJobsBetweenChannels(ctx, nil, nil, []int64{999}, 10)
	if err != nil {
		t.Fatalf("GetJobsBetweenChannels failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no jobs for unknown channel, got %d", len(got))
	}
}

func TestGetChannelIDByUsername(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	if err := st.SaveChannelMetadata(ctx, 1569206432, "theyseeku", "Finder.work"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}

	id, err := st.GetChannelIDByUsername(ctx, "theyseeku")
	if err != nil || id != 1569206432 {
		t.Fatalf("GetChannelIDByUsername = (%d, %v), want (1569206432, nil)", id, err)
	}

	id, err = st.GetChannelIDByUsername(ctx, "unknown_channel")
	if err != nil || id != 0 {
		t.Fatalf("GetChannelIDByUsername(unknown) = (%d, %v), want (0, nil)", id, err)
	}
}

func TestHandleDuplicate(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	ad1 := RawAd{
		ID:          "tg:100:1",
		Source:      "telegram",
		TGID:        "100:1",
		Payload:     `{"url":"https://t.me/c/100/1"}`,
		PublishedAt: now,
		ProcessedAt: &now,
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{ad1}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	job1 := Job{
		AdsID:    "tg:100:1",
		Title:    "Арт-директор",
		Employer: "Т-Банк",
		Body:     "Lead creative team",
	}
	if err := st.SaveJob(ctx, job1); err != nil {
		t.Fatalf("SaveJob failed: %v", err)
	}

	// Ad 2 with slightly different hyphenation/spacing
	ad2 := RawAd{
		ID:          "tg:200:2",
		Source:      "telegram",
		TGID:        "200:2",
		Payload:     `{"url":"https://t.me/c/200/2"}`,
		PublishedAt: now,
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{ad2}); err != nil {
		t.Fatalf("SaveRawAds ad2 failed: %v", err)
	}

	handled, err := st.HandleDuplicate(ctx, ad2.ID, "https://t.me/c/200/2", "АртДиректор", "ТБанк", 14)
	if err != nil {
		t.Fatalf("HandleDuplicate failed: %v", err)
	}
	if !handled {
		t.Fatalf("expected duplicate to be handled")
	}

	// Verify ad2 was marked processed
	savedAd2, err := st.GetRawAd(ctx, ad2.ID)
	if err != nil || savedAd2 == nil || savedAd2.ProcessedAt == nil {
		t.Fatalf("expected ad2 to be marked processed, got %+v", savedAd2)
	}

	// Verify extra URLs on job1
	savedJob1, err := st.GetJobByAdsID(ctx, "tg:100:1")
	if err != nil || savedJob1 == nil {
		t.Fatalf("GetJobByAdsID failed: %v", err)
	}
	if !strings.Contains(savedJob1.ExtraURLs, "https://t.me/c/200/2") {
		t.Errorf("expected extra_urls to contain ad2 URL, got %q", savedJob1.ExtraURLs)
	}

	// Calling HandleDuplicate with ad1 itself should NOT report duplicate (self-exclusion)
	selfHandled, err := st.HandleDuplicate(ctx, ad1.ID, "https://t.me/c/100/1", "Арт-директор", "Т-Банк", 14)
	if err != nil {
		t.Fatalf("HandleDuplicate self-check failed: %v", err)
	}
	if selfHandled {
		t.Errorf("expected ad1 to not be treated as a duplicate of itself")
	}
}

func TestResetRawAdsBetween(t *testing.T) {
	ctx := context.Background()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	parentAd := RawAd{
		ID:          "tg:300:1",
		Source:      "telegram",
		TGID:        "300:1",
		Payload:     `{}`,
		PublishedAt: now,
		ProcessedAt: &now,
	}
	subAd := RawAd{
		ID:          "tg:300:1#1",
		Source:      "telegram",
		TGID:        "300:1#1",
		Payload:     `{}`,
		PublishedAt: now,
		ProcessedAt: &now,
	}
	if _, err := st.SaveRawAds(ctx, []RawAd{parentAd, subAd}); err != nil {
		t.Fatalf("SaveRawAds failed: %v", err)
	}

	job := Job{
		AdsID: "tg:300:1#1",
		Title: "Manager",
		Body:  "Description",
	}
	if err := st.SaveJob(ctx, job); err != nil {
		t.Fatalf("SaveJob failed: %v", err)
	}

	since := now.Add(-1 * time.Hour)
	until := now.Add(1 * time.Hour)
	if err := st.ResetRawAdsBetween(ctx, since, until, "telegram"); err != nil {
		t.Fatalf("ResetRawAdsBetween failed: %v", err)
	}

	// 1. Parent ad should have processed_at = nil
	savedParent, err := st.GetRawAd(ctx, parentAd.ID)
	if err != nil || savedParent == nil || savedParent.ProcessedAt != nil {
		t.Errorf("expected parent ad to be pending, got %+v", savedParent)
	}

	// 2. Synthetic sub-ad should be deleted
	savedSub, _ := st.GetRawAd(ctx, subAd.ID)
	if savedSub != nil {
		t.Errorf("expected synthetic sub-ad to be deleted, got %+v", savedSub)
	}

	// 3. Job should be deleted
	savedJob, _ := st.GetJobByAdsID(ctx, job.AdsID)
	if savedJob != nil {
		t.Errorf("expected job to be deleted, got %+v", savedJob)
	}
}

func TestStore_ChannelState(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.InitSchema(ctx); err != nil {
		t.Fatalf("InitSchema failed: %v", err)
	}

	// Insert channel metadata
	if err := st.SaveChannelMetadata(ctx, 1001, "chan1", "Channel 1"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}
	if err := st.SaveChannelMetadata(ctx, 1002, "chan2", "Channel 2"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}
	if err := st.SaveChannelMetadata(ctx, 1003, "chan3", "Channel 3"); err != nil {
		t.Fatalf("SaveChannelMetadata failed: %v", err)
	}

	count, err := st.CountDistinctTelegramChannels(ctx)
	if err != nil || count != 3 {
		t.Fatalf("expected 3 channels, got count=%d, err=%v", count, err)
	}

	// Prune keeping 1001 and 1003
	if err := st.PruneChannelStateExcept(ctx, []int64{1001, 1003}); err != nil {
		t.Fatalf("PruneChannelStateExcept failed: %v", err)
	}

	count, err = st.CountDistinctTelegramChannels(ctx)
	if err != nil || count != 2 {
		t.Fatalf("expected 2 channels after prune, got count=%d, err=%v", count, err)
	}

	// Delete single
	if err := st.DeleteChannelState(ctx, 1001); err != nil {
		t.Fatalf("DeleteChannelState failed: %v", err)
	}

	count, err = st.CountDistinctTelegramChannels(ctx)
	if err != nil || count != 1 {
		t.Fatalf("expected 1 channel after delete, got count=%d, err=%v", count, err)
	}
}
