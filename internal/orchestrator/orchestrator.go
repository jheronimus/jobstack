package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/classifier"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/normalizer"
	"jobstack/internal/store"
	tgbot "jobstack/internal/telegram"
)

// Config holds runtime configuration for the scheduler orchestrator.
type Config struct {
	ConfigDir          string
	TelegramBotBaseURL string
	CheckInterval      time.Duration
}

// Orchestrator coordinates background periodic ingestion, normalization, and scheduled digest delivery.
type Orchestrator struct {
	st       *store.Store
	cfg      Config
	stopChan chan struct{}
}

// New creates a new Orchestrator instance.
func New(st *store.Store, cfg Config) *Orchestrator {
	if cfg.CheckInterval == 0 {
		cfg.CheckInterval = 1 * time.Minute
	}
	return &Orchestrator{
		st:       st,
		cfg:      cfg,
		stopChan: make(chan struct{}),
	}
}

// Start launches the background ticker loop.
func (o *Orchestrator) Start(ctx context.Context) {
	slog.Info("starting background orchestrator scheduler", "check_interval", o.cfg.CheckInterval)
	ticker := time.NewTicker(o.cfg.CheckInterval)
	defer ticker.Stop()

	// Track last fetch run
	lastFetchTime := time.Time{}

	for {
		select {
		case <-ctx.Done():
			slog.Info("orchestrator stopped via context")
			return
		case <-o.stopChan:
			slog.Info("orchestrator stopped")
			return
		case now := <-ticker.C:
			// 1. Check periodic feed fetch (every 2 hours)
			if time.Since(lastFetchTime) >= 2*time.Hour {
				slog.Info("triggering periodic scheduled feed fetch")
				if err := o.RunFetchOnce(ctx); err != nil {
					slog.Warn("periodic fetch warning", "error", err)
				}
				lastFetchTime = time.Now()
			}

			// 2. Check scheduled daily digest delivery
			scheduleStr, _ := o.st.GetSetting(ctx, "schedule")
			if scheduleStr == "" {
				scheduleStr = "11:00"
			}

			lastDigest, _ := o.st.GetLastDigest(ctx)
			var lastDigestTime *time.Time
			if lastDigest != nil {
				lastDigestTime = &lastDigest.CreatedAt
			}

			if IsTimeToRunDigest(now, scheduleStr, lastDigestTime) {
				slog.Info("scheduled daily digest time reached", "schedule", scheduleStr)
				if err := o.RunPipelineOnce(ctx); err != nil {
					slog.Error("scheduled digest pipeline error", "error", err)
				}
			}
		}
	}
}

// Stop terminates the scheduler background loop.
func (o *Orchestrator) Stop() {
	close(o.stopChan)
}

// IsTimeToRunDigest checks if the current time matches the configured daily schedule.
func IsTimeToRunDigest(now time.Time, schedule string, lastRunAt *time.Time) bool {
	parts := strings.Split(schedule, ":")
	if len(parts) != 2 {
		return false
	}
	targetHour, err1 := strconv.Atoi(parts[0])
	targetMin, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}

	currentHour := now.Hour()
	currentMin := now.Minute()

	if currentHour != targetHour || currentMin != targetMin {
		return false
	}

	// Prevent running multiple times within the same hour
	if lastRunAt != nil && time.Since(*lastRunAt) < 20*time.Hour {
		return false
	}

	return true
}

// RunPipelineOnce executes the complete sequential pipeline: Normalization -> Classification -> Digest -> Delivery.
func (o *Orchestrator) RunPipelineOnce(ctx context.Context) error {
	slog.Info("running full sequential pipeline")

	// 1. Normalization phase
	norm := normalizer.New(o.st)
	normCtx, cancelNorm := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelNorm()

	proc, saved, err := norm.ProcessPendingAds(normCtx, 100)
	if err != nil {
		slog.Warn("normalization notice", "error", err)
	} else {
		slog.Info("normalization complete", "processed", proc, "jobs_created", saved)
	}

	// 2. Query normalized jobs for classification
	jobs, err := o.st.GetJobs(ctx, 50)
	if err != nil {
		return fmt.Errorf("get jobs: %w", err)
	}
	if len(jobs) == 0 {
		slog.Info("no jobs to classify for digest")
		return nil
	}

	// 3. Classification phase
	cls := classifier.New(o.st)
	classCtx, cancelClass := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelClass()

	scoredJobs, err := cls.ClassifyJobs(classCtx, jobs)
	if err != nil {
		return fmt.Errorf("classify jobs: %w", err)
	}
	slog.Info("classification complete", "matched_jobs", len(scoredJobs))

	// 4. Digest formatting
	tmpl, _ := o.st.GetSetting(ctx, "digest_template")
	digestText := digest.Format(scoredJobs, tmpl)

	// 5. Telegram delivery
	token, _ := o.st.GetSetting(ctx, "telegram_token")
	if token == "" {
		token = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	chatIDStr, _ := o.st.GetSetting(ctx, "telegram_chat_id")
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}
	chatID, _ := strconv.ParseInt(chatIDStr, 10, 64)

	if token != "" && chatID != 0 {
		bot := tgbot.NewBot(tgbot.BotConfig{
			Token:   token,
			BaseURL: o.cfg.TelegramBotBaseURL,
		})
		if err := bot.DeliverDigest(ctx, o.st, chatID, digestText); err != nil {
			return fmt.Errorf("deliver digest: %w", err)
		}
	} else {
		_, _ = o.st.SaveDigest(ctx, digestText, "delivered")
	}

	slog.Info("pipeline run completed successfully")
	return nil
}

// RunFetchOnce executes Telegram folder and HeadHunter query ingestion.
func (o *Orchestrator) RunFetchOnce(ctx context.Context) error {
	slog.Info("executing scheduled feed ingestion")

	// 1. Fetch Telegram
	sessionPath := findSessionFile(o.cfg.ConfigDir)
	if sessionPath != "" {
		appID, _ := strconv.Atoi(os.Getenv("TG_API_ID"))
		appHash := os.Getenv("TG_API_HASH")
		if appID == 0 {
			if val, _ := o.st.GetSetting(ctx, "tg_api_id"); val != "" {
				appID, _ = strconv.Atoi(val)
			}
		}
		if appHash == "" {
			appHash, _ = o.st.GetSetting(ctx, "tg_api_hash")
		}

		if appID != 0 && appHash != "" {
			tgClient := tgfetch.NewFetcher(tgfetch.ClientConfig{
				AppID:       appID,
				AppHash:     appHash,
				SessionPath: sessionPath,
			})
			fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			_, _ = tgClient.FetchAllFolders(fetchCtx, o.st, 50)
		}
	}

	// 2. Fetch HeadHunter
	queriesRaw, _ := o.st.GetSetting(ctx, "hh_queries")
	var queries []string
	if queriesRaw != "" {
		if strings.HasPrefix(queriesRaw, "[") {
			_ = json.Unmarshal([]byte(queriesRaw), &queries)
		} else {
			for _, q := range strings.Split(queriesRaw, "\n") {
				q = strings.TrimSpace(q)
				if q != "" {
					queries = append(queries, q)
				}
			}
		}
	}
	if len(queries) == 0 {
		queries = []string{"product manager", "маркетолог", "руководитель проектов"}
	}

	hhFetcher := headhunter.NewFetcher(headhunter.Config{})
	hhCtx, cancelHH := context.WithTimeout(ctx, 3*time.Minute)
	defer cancelHH()
	_, _ = hhFetcher.FetchAllQueries(hhCtx, o.st, queries, 20)

	return nil
}

func findSessionFile(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "session.session"),
		filepath.Join(configDir, "anon.session"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}
