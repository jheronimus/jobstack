package digest

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/model"
	"jobstack/internal/tg"
)

// BuildAndDeliver gathers scored vacancies since the last run, formats the daily digest,
// saves it to the database, and delivers it via Telegram bot.
func BuildAndDeliver(ctx context.Context, st *db.Store, until *time.Time, botBaseURL string) (int, error) {
	return BuildAndDeliverBetween(ctx, st, nil, until, botBaseURL)
}

// BuildAndDeliverBetween gathers scored vacancies between since and until, formats the daily digest,
// saves it to the database, and delivers it via Telegram bot.
func BuildAndDeliverBetween(ctx context.Context, st *db.Store, since *time.Time, until *time.Time, botBaseURL string) (int, error) {
	if since == nil {
		if schedItem, err := st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil && schedItem.LastRunAt != nil {
			since = schedItem.LastRunAt
		} else {
			t := time.Now().Add(-24 * time.Hour)
			since = &t
		}
	}

	candidateJobs, err := st.GetJobsBetween(ctx, since, until, 500)
	if err != nil {
		return 0, fmt.Errorf("retrieve jobs for digest: %w", err)
	}

	if len(candidateJobs) == 0 && until == nil {
		candidateJobs, err = st.GetJobsSince(ctx, nil, 100)
		if err != nil {
			return 0, fmt.Errorf("retrieve recent jobs for digest: %w", err)
		}
	}

	minThreshold := 70
	if rawThreshold, _ := st.GetSetting(ctx, "ai_min_score"); rawThreshold != "" {
		if val, err := strconv.Atoi(rawThreshold); err == nil && val > 0 {
			minThreshold = val
		}
	}

	deliveredHistory, err := st.GetDeliveredJobsHistory(ctx, 14)
	if err != nil {
		slog.Warn("could not load delivered jobs history, skipping duplicate check", "error", err)
	}

	var scoredJobs []model.Job
	for _, j := range candidateJobs {
		if j.Score == nil || *j.Score < minThreshold {
			continue
		}
		if deliveredHistory != nil && IsJobDelivered(j, deliveredHistory) {
			slog.Info("skipping job already delivered in past 14 days", "ads_id", j.AdsID, "title", j.Title, "employer", j.Employer)
			continue
		}
		scoredJobs = append(scoredJobs, j)
	}

	slices.SortFunc(scoredJobs, func(a, b model.Job) int {
		return cmp.Compare(b.ScoreVal(), a.ScoreVal())
	})

	digestText := FormatFull(scoredJobs)
	digestID, err := st.SaveDigest(ctx, digestText, "pending_delivery")
	if err != nil {
		return len(scoredJobs), fmt.Errorf("save pending digest: %w", err)
	}

	botToken, _ := st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}

	if botToken == "" || chatIDStr == "" {
		slog.Warn("skipping telegram delivery: bot credentials not configured, marking digest delivered")
		_ = st.UpdateDigestStatus(ctx, digestID, "delivered")
		return len(scoredJobs), nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		_ = st.UpdateDigestStatus(ctx, digestID, "failed")
		return len(scoredJobs), fmt.Errorf("parse telegram chat id %q: %w", chatIDStr, err)
	}

	client := tg.NewWithBaseURL(botBaseURL, botToken, chatID)
	digestCtx, cancelDigest := context.WithTimeout(ctx, 60*time.Second)
	defer cancelDigest()

	chunks := SplitTextChunks(digestText)
	for i, chunk := range chunks {
		if err := client.Send(digestCtx, chunk); err != nil {
			return len(scoredJobs), fmt.Errorf("send digest chunk %d: %w", i+1, err)
		}
	}

	_ = st.UpdateDigestStatus(ctx, digestID, "delivered")
	slog.Info("daily digest delivered", "digest_id", digestID, "jobs_count", len(scoredJobs), "chunks", len(chunks))
	return len(scoredJobs), nil
}

// IsJobDelivered checks whether the given job has already been included in a recent digest.
func IsJobDelivered(j model.Job, deliveredHistory map[string]bool) bool {
	if len(deliveredHistory) == 0 {
		return false
	}
	if u := j.PrimaryURL(); u != "" && deliveredHistory[u] {
		return true
	}
	if j.AdsID != "" && deliveredHistory[j.AdsID] {
		return true
	}
	if j.HHID != "" {
		if deliveredHistory[j.HHID] || deliveredHistory["hh:"+j.HHID] {
			return true
		}
	}
	for _, u := range j.ExtraURLList() {
		if deliveredHistory[u] {
			return true
		}
	}
	tKey := model.CleanTextKey(j.Title)
	eKey := model.CleanEmployerKey(j.Employer)
	if tKey != "" && eKey != "" && deliveredHistory[tKey+"|"+eKey] {
		return true
	}
	return false
}
