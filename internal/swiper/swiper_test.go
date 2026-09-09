package swiper_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/swiper"
)

func setup(t *testing.T) (*swiper.Swiper, *db.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	clock := func() time.Time {
		return time.Date(2026, 9, 9, 12, 30, 0, 0, time.UTC)
	}
	return swiper.New(store, clock), store
}

func seedJob(t *testing.T, store *db.Store, id string, processedAt time.Time) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := store.SaveRawAds(ctx, []db.RawAd{
		{ID: id, Fingerprint: "fp:" + id, Source: "telegram", Payload: "{}", PublishedAt: now},
	}); err != nil {
		t.Fatalf("SaveRawAds %s failed: %v", id, err)
	}
	if err := store.MarkAdsProcessed(ctx, []string{id}); err != nil {
		t.Fatalf("MarkAdsProcessed %s failed: %v", id, err)
	}
	if _, err := store.SaveJobs(ctx, []db.Job{
		{AdsID: id, Title: "Title " + id, Employer: "Co " + id, Location: "Moscow", WorkMode: "remote", Salary: "200k", Body: "Body " + id},
	}); err != nil {
		t.Fatalf("SaveJobs %s failed: %v", id, err)
	}
	if err := store.SetAdProcessedAt(ctx, id, processedAt); err != nil {
		t.Fatalf("set processed_at for %s failed: %v", id, err)
	}
}

func TestDeck_FreshestFirstAndLimit(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()
	fixed := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)

	for i, id := range []string{"j1", "j2", "j3"} {
		seedJob(t, store, id, fixed.Add(time.Duration(i)*time.Minute))
	}

	// j3 is newest, j1 oldest. Freshest first means j3 at the front.
	deck, err := swp.Deck(ctx, 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 3 {
		t.Fatalf("expected 3 cards, got %d", len(deck.Cards))
	}
	if deck.Cards[0].AdsID != "j3" {
		t.Errorf("expected freshest j3 first, got %s", deck.Cards[0].AdsID)
	}
	if deck.Cards[2].AdsID != "j1" {
		t.Errorf("expected oldest j1 last, got %s", deck.Cards[2].AdsID)
	}
	if deck.RemainingToday != 0 {
		t.Errorf("expected 0 remaining after serving all, got %d", deck.RemainingToday)
	}

	// Limit applies and remaining reflects the leftover count.
	deck2, err := swp.Deck(ctx, 2)
	if err != nil {
		t.Fatalf("Deck limit failed: %v", err)
	}
	if len(deck2.Cards) != 2 {
		t.Fatalf("expected 2 cards with limit, got %d", len(deck2.Cards))
	}
	if deck2.RemainingToday != 1 {
		t.Errorf("expected 1 remaining with limit 2, got %d", deck2.RemainingToday)
	}
}

func TestDeck_OnlyTodayWindow(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()

	// Fixed "now" clock: Wednesday, 2026-09-09 15:30 GMT+3.
	clock := func() time.Time {
		return time.Date(2026, 9, 9, 12, 30, 0, 0, time.UTC)
	}

	// introToday processed at 07:00 GMT+3 (04:00 UTC) — same calendar day.
	seedJob(t, store, "today1", time.Date(2026, 9, 9, 4, 0, 0, 0, time.UTC))
	// yesterday processed at 22:00 GMT+3 previous day (19:00 UTC 2026-09-08) — not today.
	seedJob(t, store, "yesterday", time.Date(2026, 9, 8, 19, 0, 0, 0, time.UTC))

	swp = swiper.New(store, clock)
	deck, err := swp.Deck(ctx, 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 1 {
		t.Fatalf("expected only today's card, got %d: %+v", len(deck.Cards), deck.Cards)
	}
	if deck.Cards[0].AdsID != "today1" {
		t.Errorf("expected today1, got %s", deck.Cards[0].AdsID)
	}
}

func TestDeck_ExcludesSearchedAndSwiped(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()
	fixed := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)

	seedJob(t, store, "swiped", fixed)
	seedJob(t, store, "bugged", fixed)
	seedJob(t, store, "fresh", fixed)

	if err := swp.Swipe(ctx, "swiped", true); err != nil {
		t.Fatalf("Swipe failed: %v", err)
	}
	if err := swp.ReportBug(ctx, "bugged", "salary lost"); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	deck, err := swp.Deck(ctx, 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 1 || deck.Cards[0].AdsID != "fresh" {
		t.Errorf("expected only fresh card, got %+v", deck.Cards)
	}
}

func TestSwipe_RecordsVerdict(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()
	fixed := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	seedJob(t, store, "vote", fixed)

	if err := swp.Swipe(ctx, "vote", true); err != nil {
		t.Fatalf("Swipe failed: %v", err)
	}
	v, err := store.GetLeaderboardVerdict(ctx, "vote")
	if err != nil || v == nil {
		t.Fatalf("GetLeaderboardVerdict failed: %v", err)
	}
	if !v.Verdict {
		t.Error("expected match=true")
	}
}

func TestSwipe_EmptyIDRejected(t *testing.T) {
	swp, _ := setup(t)
	if err := swp.Swipe(context.Background(), "  ", true); err == nil {
		t.Fatal("expected error for empty ads_id")
	}
}

func TestUndo_VerdictAndBug(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()
	fixed := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)

	seedJob(t, store, "undovote", fixed)
	seedJob(t, store, "undobug", fixed)

	if err := swp.Swipe(ctx, "undovote", true); err != nil {
		t.Fatalf("Swipe failed: %v", err)
	}
	if err := swp.ReportBug(ctx, "undobug", "salary lost"); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}

	// Both ads must be excluded from the deck while reviewed.
	deck, err := swp.Deck(ctx, 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 0 {
		t.Fatalf("expected empty deck after reviews, got %+v", deck.Cards)
	}

	// Undo the verdict first.
	if err := swp.Undo(ctx, "undovote", swiper.ActionVerdict); err != nil {
		t.Fatalf("Undo verdict failed: %v", err)
	}
	if v, err := store.GetLeaderboardVerdict(ctx, "undovote"); err != nil || v != nil {
		t.Fatalf("verdict row should be gone: %v (err: %v)", v, err)
	}

	// Undo the bug.
	if err := swp.Undo(ctx, "undobug", swiper.ActionBug); err != nil {
		t.Fatalf("Undo bug failed: %v", err)
	}
	if b, err := store.BugReportByAdsID(ctx, "undobug"); err != nil || b != nil {
		t.Fatalf("bug row should be gone: %v (err: %v)", b, err)
	}

	// Both ads are servable again.
	deck, err = swp.Deck(ctx, 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 2 {
		t.Fatalf("expected 2 cards after undo, got %d: %+v", len(deck.Cards), deck.Cards)
	}
}

func TestUndo_ValidatesInput(t *testing.T) {
	swp, _ := setup(t)
	ctx := context.Background()

	if err := swp.Undo(ctx, "  ", swiper.ActionVerdict); err == nil {
		t.Fatal("expected error for empty ads_id")
	}
	if err := swp.Undo(ctx, "some:id", "bogus"); err == nil {
		t.Fatal("expected error for unknown action")
	}
}

func TestReportBug_RequiresNote(t *testing.T) {
	swp, store := setup(t)
	ctx := context.Background()
	fixed := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	seedJob(t, store, "bugme", fixed)

	err := swp.ReportBug(ctx, "bugme", "   ")
	if !errors.Is(err, swiper.ErrEmptyNote) {
		t.Fatalf("expected ErrEmptyNote, got %v", err)
	}

	if err := swp.ReportBug(ctx, "bugme", "  salary text is missing  "); err != nil {
		t.Fatalf("ReportBug failed: %v", err)
	}
	b, err := store.BugReportByAdsID(ctx, "bugme")
	if err != nil || b == nil {
		t.Fatalf("BugReportByAdsID failed: %v", err)
	}
	if b.Note != "salary text is missing" {
		t.Errorf("expected trimmed note, got %q", b.Note)
	}
}

func TestDeck_Empty(t *testing.T) {
	swp, _ := setup(t)
	deck, err := swp.Deck(context.Background(), 10)
	if err != nil {
		t.Fatalf("Deck failed: %v", err)
	}
	if len(deck.Cards) != 0 {
		t.Errorf("expected empty deck, got %+v", deck.Cards)
	}
}
