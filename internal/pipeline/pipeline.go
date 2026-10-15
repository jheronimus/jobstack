package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"jobstack/internal/clean"
	"jobstack/internal/db"
	"jobstack/internal/digest"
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
	Until              *time.Time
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

// BuildDigest executes the sequential filtering and ranking phase, saving the formatted digest as pending_delivery.
func (p *Pipeline) BuildDigest(ctx context.Context) (*db.Digest, Result, error) {
	var res Result
	slog.Info("building digest: filtering and ranking")

	// 1. Cleaning / normalization phase
	cleaner := clean.New(p.st)
	normCtx, cancelNorm := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelNorm()

	proc, saved, err := cleaner.ProcessAllPending(normCtx, 100)
	if err != nil {
		slog.Warn("clean notice", "error", err)
	} else {
		slog.Info("clean phase completed", "processed_ads", proc, "saved_jobs", saved)
	}
	res.ProcessedAds = proc
	res.SavedJobs = saved

	// 2. Ranking phase
	// Clean cross-channel duplicates before candidate selection
	if deleted, err := p.st.DeduplicateJobs(ctx, 14); err == nil && deleted > 0 {
		slog.Info("pre-ranking deduplication cleaned jobs", "deleted_duplicates", deleted)
	}

	var since *time.Time
	if schedItem, err := p.st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil && schedItem.LastRunAt != nil {
		since = schedItem.LastRunAt
	} else {
		t := time.Now().Add(-24 * time.Hour)
		since = &t
	}

	candidateJobs, err := p.st.GetJobsBetween(ctx, since, p.cfg.Until, 200)
	if err != nil {
		return nil, res, fmt.Errorf("retrieve normalized jobs: %w", err)
	}

	if len(candidateJobs) == 0 && p.cfg.Until == nil {
		candidateJobs, err = p.st.GetJobsSince(ctx, nil, 50)
		if err != nil {
			return nil, res, fmt.Errorf("retrieve recent jobs: %w", err)
		}
	}

	if len(candidateJobs) == 0 {
		slog.Info("no jobs available for ranking and digest delivery")
		return nil, res, nil
	}

	cls := rank.New(p.st)
	classCtx, cancelClass := context.WithTimeout(ctx, 10*time.Minute)
	defer cancelClass()

	scoredJobs, err := cls.RankJobs(classCtx, candidateJobs)
	now := time.Now().UTC()
	if err != nil {
		_ = p.st.RecordTaskRun(ctx, "rank", now, "error", err.Error(), 0)
		return nil, res, fmt.Errorf("rank jobs: %w", err)
	}
	res.ScoredJobs = len(scoredJobs)
	slog.Info("ranking phase completed", "scored_count", len(scoredJobs))
	_ = p.st.RecordTaskRun(ctx, "rank", now, "success", fmt.Sprintf("оценено %d вакансий", len(candidateJobs)), len(candidateJobs))

	fullDigestText := digest.FormatFull(scoredJobs)
	digestID, err := p.st.SaveDigest(ctx, fullDigestText, "pending_delivery")
	if err != nil {
		return nil, res, fmt.Errorf("save pending digest: %w", err)
	}

	d := &db.Digest{
		ID:         digestID,
		DigestText: fullDigestText,
		Status:     "pending_delivery",
		CreatedAt:  now,
	}
	return d, res, nil
}

// DeliverPendingDigest delivers a pending digest to Telegram and updates its status to delivered.
func (p *Pipeline) DeliverPendingDigest(ctx context.Context, d *db.Digest) error {
	if d == nil {
		return nil
	}

	botToken, _ := p.st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := p.st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}

	if botToken == "" || chatIDStr == "" {
		slog.Warn("skipping telegram delivery: bot credentials not configured, marking digest delivered")
		_ = p.st.UpdateDigestStatus(ctx, d.ID, "delivered")
		return nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		_ = p.st.UpdateDigestStatus(ctx, d.ID, "failed")
		return fmt.Errorf("parse telegram chat id %q: %w", chatIDStr, err)
	}

	bot := tgbot.NewBot(tgbot.BotConfig{
		Token:   botToken,
		BaseURL: p.cfg.TelegramBotBaseURL,
	})

	digestCtx, cancelDigest := context.WithTimeout(ctx, 60*time.Second)
	defer cancelDigest()

	chunks := digest.SplitTextChunks(d.DigestText)
	for i, chunk := range chunks {
		if err := bot.SendMessage(digestCtx, chatID, chunk, "HTML"); err != nil {
			return fmt.Errorf("send daily digest chunk %d: %w", i+1, err)
		}
	}

	if err := p.st.UpdateDigestStatus(ctx, d.ID, "delivered"); err != nil {
		slog.Warn("failed to update digest status to delivered", "error", err)
	}
	slog.Info("digest delivered successfully", "digest_id", d.ID, "chunks", len(chunks))
	return nil
}

// Run executes the full digest cycle: builds digest if needed, and delivers pending digest.
func (p *Pipeline) Run(ctx context.Context) (Result, error) {
	slog.Info("running full pipeline")

	// Check if there is already an undelivered pending digest
	pending, err := p.st.GetPendingDigest(ctx)
	if err != nil {
		slog.Warn("check pending digest error", "error", err)
	}

	if pending != nil {
		slog.Info("found existing pending digest awaiting delivery", "digest_id", pending.ID)
		if err := p.DeliverPendingDigest(ctx, pending); err != nil {
			return Result{Delivered: false}, err
		}
		return Result{Delivered: true}, nil
	}

	d, res, err := p.BuildDigest(ctx)
	if err != nil {
		return res, err
	}
	if d == nil {
		return res, nil
	}

	botToken, _ := p.st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := p.st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}
	if botToken == "" || chatIDStr == "" {
		_ = p.st.UpdateDigestStatus(ctx, d.ID, "delivered")
		res.Delivered = false
		return res, nil
	}

	if err := p.DeliverPendingDigest(ctx, d); err != nil {
		res.Delivered = false
		return res, err
	}

	res.Delivered = true
	if p.cfg.Until != nil {
		_ = p.st.UpdateScheduleLastRun(ctx, "digest", *p.cfg.Until)
		_ = p.st.RecordTaskRun(context.Background(), "digest", *p.cfg.Until, "success", fmt.Sprintf("оценено %d вакансий", res.ScoredJobs), res.ScoredJobs)
	}
	slog.Info("pipeline finished and digest delivered")
	return res, nil
}
