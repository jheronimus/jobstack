package telegram_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"jobstack/internal/db"
	"jobstack/internal/fetch/telegram"
)

func TestCleanTextAndFingerprint(t *testing.T) {
	text1 := "  Senior Go Developer at Google \n\n Salary: $200k \n Remote "
	text2 := "Senior Go Developer at Google\nSalary: $200k\nRemote"

	cleaned1 := telegram.CleanText(text1)
	cleaned2 := telegram.CleanText(text2)

	if cleaned1 != cleaned2 {
		t.Fatalf("expected identical cleaned text, got %q vs %q", cleaned1, cleaned2)
	}

	fp1 := telegram.ComputeFingerprint(text1)
	fp2 := telegram.ComputeFingerprint(text2)

	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected identical non-empty fingerprints, got %q vs %q", fp1, fp2)
	}

	// Empty text produces empty fingerprint
	if fpEmpty := telegram.ComputeFingerprint("   \n\t  "); fpEmpty != "" {
		t.Fatalf("expected empty fingerprint for blank text, got %q", fpEmpty)
	}
}

func TestParseMessageToRawAd(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	msg := telegram.MessageInput{
		ChannelID:       100123456,
		ChannelUsername: "tech_jobs_feed",
		Category:        "management",
		MessageID:       501,
		Text:            "Hiring: VP of Product\nLocation: Remote\nSalary: 350k RUB",
		Date:            now,
		Views:           1200,
		Forwards:        15,
	}

	ad, ok := telegram.ParseMessageToRawAd(msg)
	if !ok || ad == nil {
		t.Fatal("expected message to be parsed successfully")
	}

	if ad.ID != "tg:100123456:501" {
		t.Errorf("expected ID 'tg:100123456:501', got %q", ad.ID)
	}
	if ad.Source != "telegram" {
		t.Errorf("expected Source 'telegram', got %q", ad.Source)
	}
	if ad.Category != "management" {
		t.Errorf("expected Category 'management', got %q", ad.Category)
	}
	if ad.Fingerprint == "" {
		t.Error("expected non-empty Fingerprint")
	}
	if ad.PublishedAt != now {
		t.Errorf("expected PublishedAt %v, got %v", now, ad.PublishedAt)
	}
	if ad.OriginURL("tech_jobs_feed") != "https://t.me/tech_jobs_feed/501" {
		t.Errorf("expected OriginURL with username, got %q", ad.OriginURL("tech_jobs_feed"))
	}
	if ad.OriginURL("") != "https://t.me/c/100123456/501" {
		t.Errorf("expected OriginURL without username, got %q", ad.OriginURL(""))
	}
}

func TestParseMessageToRawAd_SkipEmptyAndService(t *testing.T) {
	// Empty text message
	emptyMsg := telegram.MessageInput{
		ChannelID: 1001,
		MessageID: 502,
		Text:      "   \n  ",
		Date:      time.Now().UTC(),
	}
	if _, ok := telegram.ParseMessageToRawAd(emptyMsg); ok {
		t.Error("expected empty message to be skipped")
	}

	// Service event message (e.g. pinned message, channel title changed)
	serviceMsg := telegram.MessageInput{
		ChannelID: 1001,
		MessageID: 503,
		Text:      "Channel photo updated",
		IsService: true,
		Date:      time.Now().UTC(),
	}
	if _, ok := telegram.ParseMessageToRawAd(serviceMsg); ok {
		t.Error("expected service message to be skipped")
	}
}

func TestSaveChannelMessagesToStore(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("OpenInMemory failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	messages := []telegram.MessageInput{
		{
			ChannelID:       2001,
			ChannelUsername: "marketing_jobs",
			Category:        "marketing",
			MessageID:       101,
			Text:            "Lead Product Marketer at Acme Corp\nSalary: $150k",
			Date:            now.Add(-10 * time.Minute),
		},
		{
			ChannelID:       2001,
			ChannelUsername: "marketing_jobs",
			Category:        "marketing",
			MessageID:       102,
			Text:            "Brand Manager required\nRemote friendly",
			Date:            now.Add(-5 * time.Minute),
		},
	}

	saved, err := telegram.IngestMessages(ctx, st, messages)
	if err != nil {
		t.Fatalf("IngestMessages failed: %v", err)
	}
	if saved != 2 {
		t.Errorf("expected 2 saved messages, got %d", saved)
	}

	// Verify latest message ID checkpoint is updated
	latestID, err := st.GetLatestMessageID(ctx, 2001)
	if err != nil {
		t.Fatalf("GetLatestMessageID failed: %v", err)
	}
	if latestID != 102 {
		t.Errorf("expected latest message ID 102, got %d", latestID)
	}

	// Re-ingest same messages -> 0 new saved
	reSaved, err := telegram.IngestMessages(ctx, st, messages)
	if err != nil {
		t.Fatalf("IngestMessages re-insert failed: %v", err)
	}
	if reSaved != 0 {
		t.Errorf("expected 0 re-saved messages, got %d", reSaved)
	}
}

func TestExtractMessageText(t *testing.T) {
	msg := &tg.Message{
		Message: "Описание вакансии на GeekJob.ru",
		Entities: []tg.MessageEntityClass{
			&tg.MessageEntityTextURL{
				Offset: 0,
				Length: 29,
				URL:    "https://geekjob.ru/vacancy/123",
			},
		},
	}

	res := telegram.ExtractMessageText(msg)
	if !strings.Contains(res, "https://geekjob.ru/vacancy/123") {
		t.Fatalf("expected extracted URL in message text, got %q", res)
	}
}

