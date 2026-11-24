package main

import (
	"strings"
	"testing"
	"time"
)

func TestStore_SettingsAndSchedule(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	val, err := st.GetSetting(ctx, "schedule")
	if err != nil || val != "11:00" {
		t.Fatalf("default schedule = (%q, %v), want ('11:00', nil)", val, err)
	}
	if err := st.SetSetting(ctx, "schedule", "12:30"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	val, _ = st.GetSetting(ctx, "schedule")
	if val != "12:30" {
		t.Fatalf("updated schedule = %q, want 12:30", val)
	}

	sched, err := st.GetScheduleTask(ctx, "tg")
	if err != nil || sched == nil || !sched.IsEnabled {
		t.Fatalf("GetScheduleTask(tg) = (%+v, %v)", sched, err)
	}
	if err := st.RecordTaskRun(ctx, "tg", time.Now().UTC(), "success", "processed 5 ads", 5); err != nil {
		t.Fatalf("RecordTaskRun: %v", err)
	}
	sched, _ = st.GetScheduleTask(ctx, "tg")
	if sched.LastStatus != "success" || sched.LastCount != 5 {
		t.Fatalf("recorded task = %+v", sched)
	}
}

func TestStore_RawAdsAndJobsLifecycle(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	pubAt := time.Now().UTC()
	ads := []RawAd{
		{ID: "hh:1001", Fingerprint: "fp1001", Source: "hh", HHID: "1001", Payload: "PM ad", PublishedAt: pubAt},
		{ID: "tg:channel:50", Fingerprint: "fp50", Source: "telegram", TGID: "channel:50", Payload: "Marketing ad", PublishedAt: pubAt},
	}

	if saved, err := st.SaveRawAds(ctx, ads); err != nil || saved != 2 {
		t.Fatalf("SaveRawAds = (%d, %v), want (2, nil)", saved, err)
	}
	if count, err := st.CountPendingRawAds(ctx); err != nil || count != 2 {
		t.Fatalf("CountPendingRawAds = (%d, %v), want (2, nil)", count, err)
	}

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
		t.Fatalf("SaveJob: %v", err)
	}

	j, err := st.GetJobByAdsID(ctx, "hh:1001")
	if err != nil || j == nil || !j.IsEligible || j.Town != "Москва" {
		t.Fatalf("GetJobByAdsID = (%+v, %v)", j, err)
	}
	if jobs, err := st.GetJobsEvaluatedSince(ctx, pubAt.Add(-time.Hour)); err != nil || len(jobs) != 1 {
		t.Fatalf("GetJobsEvaluatedSince = (%d, %v), want 1", len(jobs), err)
	}

	if err := st.MarkAdsProcessed(ctx, []string{"hh:1001", "tg:channel:50"}); err != nil {
		t.Fatalf("MarkAdsProcessed: %v", err)
	}
	if err := st.ResetLastNRawAds(ctx, 2); err != nil {
		t.Fatalf("ResetLastNRawAds: %v", err)
	}

	pendingAfter, err := st.GetPendingRawAds(ctx, 10)
	if err != nil || len(pendingAfter) != 2 {
		t.Fatalf("pending after reset = (%d, %v), want 2", len(pendingAfter), err)
	}
	eligibleAfter, err := st.GetEligibleJobs(ctx, 10)
	if err != nil || len(eligibleAfter) != 0 {
		t.Fatalf("eligible after reset = (%d, %v), want 0", len(eligibleAfter), err)
	}
}

func TestStore_DigestsAndIntervals(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	dID, err := st.SaveDigest(ctx, "Daily digest sample", "delivered")
	if err != nil || dID == 0 {
		t.Fatalf("SaveDigest = (%d, %v)", dID, err)
	}

	lastD, err := st.GetLastDigest(ctx)
	if err != nil || lastD == nil || lastD.DigestText != "Daily digest sample" {
		t.Fatalf("GetLastDigest = (%+v, %v)", lastD, err)
	}

	since, until, err := st.GetLastDigestInterval(ctx)
	if err != nil || until.Sub(since) < 23*time.Hour || until.Sub(since) > 25*time.Hour {
		t.Fatalf("GetLastDigestInterval = (%v, %v, %v)", since, until, err)
	}
	if upcomingSince, err := st.GetUpcomingDigestSince(ctx); err != nil || upcomingSince.IsZero() {
		t.Fatalf("GetUpcomingDigestSince = (%v, %v)", upcomingSince, err)
	}
}

func TestStore_GetJobsBetweenChannels(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	pubAt := time.Now().UTC()
	_, _ = st.SaveRawAds(ctx, []RawAd{
		{ID: "tg:111:1", Fingerprint: "fp111", Source: "telegram", TGID: "111:1", Payload: "ad1", PublishedAt: pubAt},
		{ID: "tg:222:1", Fingerprint: "fp222", Source: "telegram", TGID: "222:1", Payload: "ad2", PublishedAt: pubAt},
	})
	_ = st.SaveJob(ctx, Job{AdsID: "tg:111:1", Title: "Marketing 1", Body: "body", IsEligible: true})
	_ = st.SaveJob(ctx, Job{AdsID: "tg:222:1", Title: "Marketing 2", Body: "body", IsEligible: true})

	cases := []struct {
		name     string
		channels []int64
		wantLen  int
	}{
		{"single channel", []int64{111}, 1},
		{"multiple channels", []int64{111, 222}, 2},
		{"unknown channel", []int64{999}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := st.GetJobsBetweenChannels(ctx, nil, nil, tc.channels, 10)
			if err != nil || len(got) != tc.wantLen {
				t.Fatalf("GetJobsBetweenChannels(%v) = (%d, %v), want %d", tc.channels, len(got), err, tc.wantLen)
			}
		})
	}
}

func TestStore_HandleDuplicate(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	ad1 := RawAd{ID: "tg:100:1", Source: "telegram", TGID: "100:1", Payload: `{"url":"https://t.me/c/100/1"}`, PublishedAt: now, ProcessedAt: &now}
	ad2 := RawAd{ID: "tg:200:2", Source: "telegram", TGID: "200:2", Payload: `{"url":"https://t.me/c/200/2"}`, PublishedAt: now}
	if _, err := st.SaveRawAds(ctx, []RawAd{ad1, ad2}); err != nil {
		t.Fatalf("SaveRawAds: %v", err)
	}
	if err := st.SaveJob(ctx, Job{AdsID: "tg:100:1", Title: "Арт-директор", Employer: "Т-Банк", Body: "Lead creative"}); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}

	handled, err := st.HandleDuplicate(ctx, ad2.ID, "https://t.me/c/200/2", "АртДиректор", "ТБанк", 14)
	if err != nil || !handled {
		t.Fatalf("HandleDuplicate(ad2) = (%v, %v), want (true, nil)", handled, err)
	}
	savedAd2, _ := st.GetRawAd(ctx, ad2.ID)
	if savedAd2 == nil || savedAd2.ProcessedAt == nil {
		t.Fatalf("expected ad2 marked processed, got %+v", savedAd2)
	}
	savedJob1, _ := st.GetJobByAdsID(ctx, "tg:100:1")
	if savedJob1 == nil || !strings.Contains(savedJob1.ExtraURLs, "https://t.me/c/200/2") {
		t.Errorf("expected extra_urls to include ad2 URL, got %+v", savedJob1)
	}

	// Self-exclusion: ad1 must not match itself as duplicate
	selfHandled, err := st.HandleDuplicate(ctx, ad1.ID, "https://t.me/c/100/1", "Арт-директор", "Т-Банк", 14)
	if err != nil || selfHandled {
		t.Errorf("HandleDuplicate(self) = (%v, %v), want (false, nil)", selfHandled, err)
	}
}

func TestStore_ResetRawAdsBetween(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	parentAd := RawAd{ID: "tg:300:1", Source: "telegram", TGID: "300:1", Payload: `{}`, PublishedAt: now, ProcessedAt: &now}
	subAd := RawAd{ID: "tg:300:1#1", Source: "telegram", TGID: "300:1#1", Payload: `{}`, PublishedAt: now, ProcessedAt: &now}
	_, _ = st.SaveRawAds(ctx, []RawAd{parentAd, subAd})
	_ = st.SaveJob(ctx, Job{AdsID: "tg:300:1#1", Title: "Manager", Body: "Description"})

	if err := st.ResetRawAdsBetween(ctx, now.Add(-time.Hour), now.Add(time.Hour), "telegram"); err != nil {
		t.Fatalf("ResetRawAdsBetween: %v", err)
	}

	if savedParent, _ := st.GetRawAd(ctx, parentAd.ID); savedParent == nil || savedParent.ProcessedAt != nil {
		t.Errorf("expected parent ad reset to pending, got %+v", savedParent)
	}
	if savedSub, _ := st.GetRawAd(ctx, subAd.ID); savedSub != nil {
		t.Errorf("expected synthetic sub-ad deleted, got %+v", savedSub)
	}
	if savedJob, _ := st.GetJobByAdsID(ctx, "tg:300:1#1"); savedJob != nil {
		t.Errorf("expected job deleted, got %+v", savedJob)
	}
}

func TestStore_ChannelState(t *testing.T) {
	ctx := t.Context()
	st, err := OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory: %v", err)
	}
	defer st.Close()

	_ = st.SaveChannelMetadata(ctx, 1001, "chan1", "Channel 1")
	_ = st.SaveChannelMetadata(ctx, 1002, "chan2", "Channel 2")
	_ = st.SaveChannelMetadata(ctx, 1003, "chan3", "Channel 3")

	if id, err := st.GetChannelIDByUsername(ctx, "chan2"); err != nil || id != 1002 {
		t.Fatalf("GetChannelIDByUsername(chan2) = (%d, %v), want (1002, nil)", id, err)
	}
	if id, err := st.GetChannelIDByUsername(ctx, "unknown"); err != nil || id != 0 {
		t.Fatalf("GetChannelIDByUsername(unknown) = (%d, %v), want (0, nil)", id, err)
	}

	if err := st.PruneChannelStateExcept(ctx, []int64{1001, 1003}); err != nil {
		t.Fatalf("PruneChannelStateExcept: %v", err)
	}
	if count, _ := st.CountDistinctTelegramChannels(ctx); count != 2 {
		t.Fatalf("count after prune = %d, want 2", count)
	}

	if err := st.DeleteChannelState(ctx, 1001); err != nil {
		t.Fatalf("DeleteChannelState: %v", err)
	}
	if count, _ := st.CountDistinctTelegramChannels(ctx); count != 1 {
		t.Fatalf("count after delete = %d, want 1", count)
	}
}
