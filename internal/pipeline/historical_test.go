package pipeline_test

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/filter"
	"jobstack/internal/rank"
	"jobstack/internal/telegram"
)

func TestVerifyAgainstHistoricalData(t *testing.T) {
	if os.Getenv("JOBSTACK_LIVE_TESTS") == "" {
		t.Skip("skipping live historical test: set JOBSTACK_LIVE_TESTS=1 to run")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		t.Skip("skipping historical test: cannot find home directory")
	}
	dbPath := filepath.Join(homeDir, ".local", "share", "jobstack", "jobstack.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Skipf("skipping historical test: %s does not exist", dbPath)
	}

	// Check if live llmd is available on localhost:8080
	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Get("http://127.0.0.1:8080/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Skip("skipping historical test: live llmd daemon not reachable on localhost:8080")
	}
	_ = resp.Body.Close()

	ctx := context.Background()
	realDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open real db: %v", err)
	}
	defer realDB.Close()

	adIDs := []string{
		"hh:137904140",
		"hh:138107322",
		"tg:1221438812:4810",
		"tg:1274092398:5208",
		"hh:138116486",
	}

	var rawAds []db.RawAd
	for _, id := range adIDs {
		var (
			adID        string
			fingerprint string
			source      string
			category    string
			payload     string
			publishedAt string
		)
		err := realDB.QueryRowContext(ctx, "SELECT id, fingerprint, source, category, payload, published_at FROM ads WHERE id = ?", id).
			Scan(&adID, &fingerprint, &source, &category, &payload, &publishedAt)
		if err != nil {
			t.Logf("ad %s not found in local db: %v", id, err)
			continue
		}
		tm, _ := time.Parse(time.RFC3339, publishedAt)
		rawAds = append(rawAds, db.RawAd{
			ID:          adID,
			Fingerprint: fingerprint,
			Source:      source,
			Category:    category,
			Payload:     payload,
			PublishedAt: tm,
		})
	}

	if len(rawAds) == 0 {
		t.Skip("no target ads found in jobstack.db")
	}

	memStore, err := db.OpenInMemory(ctx)
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	defer memStore.Close()

	_ = memStore.SetSetting(ctx, "llmd_endpoint", "http://127.0.0.1:8080")
	_ = memStore.SetSetting(ctx, "ai_look_for", "Lead Product Manager, Product Marketing, Media / Content Management, Remote")
	_ = memStore.SetSetting(ctx, "ai_avoid", "Software Engineering, DevOps, Business Analyst, MLM, Finance/Crypto")
	_ = memStore.SetSetting(ctx, "ai_min_score", "70")

	if _, err := memStore.SaveRawAds(ctx, rawAds); err != nil {
		t.Fatalf("save raw ads: %v", err)
	}

	filt := filter.New(memStore)
	proc, saved, err := filt.ProcessPendingAds(ctx, len(rawAds))
	if err != nil {
		t.Fatalf("filter error: %v", err)
	}
	t.Logf("Filter processed %d ads, saved %d jobs", proc, saved)

	jobs, err := memStore.GetJobsSince(ctx, nil, 100)
	if err != nil {
		t.Fatalf("get jobs: %v", err)
	}

	for _, j := range jobs {
		scoreVal := 0
		if j.Score != nil {
			scoreVal = *j.Score
		}
		t.Logf("Extracted Job: %s | %s | %s | Mode: %s | Score: %d", j.AdsID, j.Title, j.Employer, j.WorkMode, scoreVal)
	}

	classifier := rank.New(memStore)
	scoredJobs, err := classifier.RankJobs(ctx, jobs)
	if err != nil {
		t.Fatalf("rank error: %v", err)
	}

	t.Logf("Ranking completed: %d jobs scored", len(scoredJobs))
	for _, sj := range scoredJobs {
		t.Logf("[%d pts] %s - %s (%s) | Reason: %s",
			sj.Score, sj.Job.Title, sj.Job.Employer, sj.Job.WorkMode, sj.FitReason)
	}

	digestHTML := digest.FormatFull(scoredJobs)
	t.Logf("\n=== Formatted Telegram HTML Digest ===\n%s", digestHTML)

	// Deliver to user's Telegram if token & chat_id are present in jobstack.db
	var tgToken, tgChatIDStr string
	_ = realDB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'telegram_token'").Scan(&tgToken)
	_ = realDB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'telegram_chat_id'").Scan(&tgChatIDStr)

	if tgToken != "" && tgChatIDStr != "" {
		chatID, err := strconv.ParseInt(tgChatIDStr, 10, 64)
		if err == nil {
			bot := telegram.NewBot(telegram.BotConfig{Token: tgToken})
			err = bot.DeliverDigest(ctx, memStore, chatID, digestHTML)
			if err != nil {
				t.Logf("Failed to deliver test digest to Telegram: %v", err)
			} else {
				t.Logf("Successfully delivered test digest to Telegram chat %d!", chatID)
			}
		}
	}
}
