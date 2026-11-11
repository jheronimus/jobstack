package main

import (
	"context"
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

	eligible, err := st.GetEligibleJobs(ctx, 10)
	if err != nil || len(eligible) != 1 {
		t.Fatalf("GetEligibleJobs failed: len=%d, err=%v", len(eligible), err)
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

