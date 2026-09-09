package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	"jobstack/internal/filter"
	"jobstack/internal/rank"
	tgbot "jobstack/internal/telegram"
)

// Result summarizes a single pipeline run for callers and logging.
type Result struct {
	ProcessedAds int
	SavedJobs    int
	ScoredJobs   int
	Delivered    bool
}

// Config holds runtime configuration for the pipeline.
type Config struct {
	TelegramBotBaseURL string
}

// Pipeline executes the sequential Filter → Rank → Digest → Deliver cycle.
// It is the single deep module behind both the scheduled daily run and the
// on-demand WebUI/CLI trigger, so the two paths can never diverge.
type Pipeline struct {
	st  *db.Store
	cfg Config
}

// New creates a Pipeline instance.
func New(st *db.Store, cfg Config) *Pipeline {
	return &Pipeline{st: st, cfg: cfg}
}

// Run executes the full digest cycle and records the delivered digest.
func (p *Pipeline) Run(ctx context.Context) (Result, error) {
	var res Result
	slog.Info("running full pipeline")

	// 1. Filtering / normalization phase
	filt := filter.New(p.st)
	normCtx, cancelNorm := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelNorm()

	proc, saved, err := filt.ProcessAllPending(normCtx, 100)
	if err != nil {
		slog.Warn("filter notice", "error", err)
	} else {
		slog.Info("filter phase completed", "processed_ads", proc, "saved_jobs", saved)
	}
	res.ProcessedAds = proc
	res.SavedJobs = saved

	// 2. Ranking phase
	// Clean cross-channel duplicates and shorten long bodies before candidate selection
	if deleted, err := p.st.DeduplicateJobs(ctx, 14); err == nil && deleted > 0 {
		slog.Info("pre-ranking deduplication cleaned jobs", "deleted_duplicates", deleted)
	}
	if shortened, err := p.st.CleanAndShortenJobBodies(ctx, 14, headhunter.ExtractBulletPoints); err == nil && shortened > 0 {
		slog.Info("pre-ranking shortened long job bodies", "shortened_jobs", shortened)
	}

	var since *time.Time
	if schedItem, err := p.st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil && schedItem.LastRunAt != nil {
		since = schedItem.LastRunAt
	} else {
		t := time.Now().Add(-24 * time.Hour)
		since = &t
	}

	candidateJobs, err := p.st.GetJobsSince(ctx, since, 200)
	if err != nil {
		return res, fmt.Errorf("retrieve normalized jobs: %w", err)
	}

	if len(candidateJobs) == 0 {
		candidateJobs, err = p.st.GetJobsSince(ctx, nil, 50)
		if err != nil {
			return res, fmt.Errorf("retrieve recent jobs: %w", err)
		}
	}

	if len(candidateJobs) == 0 {
		slog.Info("no jobs available for ranking and digest delivery")
		return res, nil
	}

	cls := rank.New(p.st)
	classCtx, cancelClass := context.WithTimeout(ctx, 10*time.Minute)
	defer cancelClass()

	scoredJobs, err := cls.RankJobs(classCtx, candidateJobs)
	now := time.Now().UTC()
	if err != nil {
		_ = p.st.RecordTaskRun(ctx, "rank", now, "error", err.Error(), 0)
		return res, fmt.Errorf("rank jobs: %w", err)
	}
	res.ScoredJobs = len(scoredJobs)
	slog.Info("ranking phase completed", "scored_count", len(scoredJobs))
	_ = p.st.RecordTaskRun(ctx, "rank", now, "success", fmt.Sprintf("оценено %d вакансий", len(candidateJobs)), len(candidateJobs))

	// 3. Digest formatting & delivery
	fullDigestText := digest.FormatFull(scoredJobs)

	botToken, _ := p.st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := p.st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}

	if botToken == "" || chatIDStr == "" {
		slog.Warn("skipping telegram delivery: bot credentials not configured, saving digest to store")
		_, _ = p.st.SaveDigest(ctx, fullDigestText, "delivered")
		res.Delivered = false
		return res, nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		_, _ = p.st.SaveDigest(ctx, fullDigestText, "failed")
		return res, fmt.Errorf("parse telegram chat id %q: %w", chatIDStr, err)
	}

	bot := tgbot.NewBot(tgbot.BotConfig{
		Token:   botToken,
		BaseURL: p.cfg.TelegramBotBaseURL,
	})

	digestCtx, cancelDigest := context.WithTimeout(ctx, 60*time.Second)
	defer cancelDigest()

	chunks := digest.FormatChunks(scoredJobs)
	for i, chunk := range chunks {
		if err := bot.SendMessage(digestCtx, chatID, chunk, "HTML"); err != nil {
			_, _ = p.st.SaveDigest(ctx, fullDigestText, "failed")
			return res, fmt.Errorf("send daily digest chunk %d: %w", i+1, err)
		}
	}

	_, _ = p.st.SaveDigest(ctx, fullDigestText, "delivered")
	res.Delivered = true
	slog.Info("pipeline finished and digest delivered", "chunks", len(chunks))
	return res, nil
}
