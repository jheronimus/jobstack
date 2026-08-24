package cron

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/browse"
	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/filter"
	"jobstack/internal/rank"
	tgbot "jobstack/internal/telegram"
)

// AppLocation defines the fixed GMT+3 timezone for Jobstack.
var AppLocation = time.FixedZone("GMT+3", 3*60*60)

// Config holds runtime configuration for the cron scheduler.
type Config struct {
	ConfigDir          string
	TelegramBotBaseURL string
	CheckInterval      time.Duration
}

// Scheduler coordinates background periodic ingestion, filtering, scheduled digest delivery, and HeadHunter automation.
type Scheduler struct {
	st       *db.Store
	cfg      Config
	stopChan chan struct{}
}

// New creates a new Scheduler instance.
func New(st *db.Store, cfg Config) *Scheduler {
	if cfg.CheckInterval == 0 {
		cfg.CheckInterval = 1 * time.Minute
	}
	return &Scheduler{
		st:       st,
		cfg:      cfg,
		stopChan: make(chan struct{}),
	}
}

// Start launches the background ticker loop.
func (s *Scheduler) Start(ctx context.Context) {
	slog.Info("starting background cron scheduler", "check_interval", s.cfg.CheckInterval)
	ticker := time.NewTicker(s.cfg.CheckInterval)
	defer ticker.Stop()

	lastFetchTime := time.Time{}
	lastFilterTime := time.Time{}
	lastHHRaiseTime := time.Time{}
	lastHHRefreshTime := time.Time{}

	for {
		select {
		case <-ctx.Done():
			slog.Info("cron scheduler stopped via context cancellation")
			return
		case <-s.stopChan:
			slog.Info("cron scheduler stopped")
			return
		case <-ticker.C:
			now := time.Now().In(AppLocation)

			// 1. Hourly ingestion (Telegram channels + HeadHunter search)
			if time.Since(lastFetchTime) >= 1*time.Hour {
				slog.Info("triggering periodic feed fetch")
				if err := s.RunFetchOnce(ctx); err != nil {
					slog.Warn("feed fetch encounter warning", "error", err)
				}
				lastFetchTime = now
			}

			// Periodic background filtering of pending raw ads
			if time.Since(lastFilterTime) >= 2*time.Minute {
				go func() {
					filt := filter.New(s.st)
					filtCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
					defer cancel()
					proc, saved, err := filt.ProcessAllPending(filtCtx, 100)
					if err != nil {
						slog.Warn("background filter warning", "error", err)
					} else if proc > 0 {
						slog.Info("background filter processed pending ads", "processed", proc, "saved_jobs", saved)
					}
				}()
				lastFilterTime = now
			}

			// 2. HeadHunter Auto-Raise (~every 4 hours with human jitter)
			hhRaiseEnabled, _ := s.st.GetSetting(ctx, "hh_raise_enabled")
			if hhRaiseEnabled == "" {
				hhRaiseEnabled, _ = s.st.GetSetting(ctx, "hh_auto_raise")
			}
			if hhRaiseEnabled == "true" || hhRaiseEnabled == "1" || hhRaiseEnabled == "" {
				if time.Since(lastHHRaiseTime) >= (4*time.Hour + getRandomJitter(30*time.Minute)) {
					slog.Info("triggering scheduled HeadHunter resume raise")
					if err := s.RunHHRaiseOnce(ctx); err != nil {
						slog.Warn("scheduled resume raise notice", "error", err)
					}
					lastHHRaiseTime = now
				}
			}

			// 3. HeadHunter Activity Refresh (~every 6 hours with jitter)
			hhRefreshEnabled, _ := s.st.GetSetting(ctx, "hh_refresh_enabled")
			if hhRefreshEnabled == "" {
				hhRefreshEnabled, _ = s.st.GetSetting(ctx, "hh_auto_refresh")
			}
			if hhRefreshEnabled == "true" || hhRefreshEnabled == "1" {
				if time.Since(lastHHRefreshTime) >= (6*time.Hour + getRandomJitter(45*time.Minute)) {
					slog.Info("triggering scheduled HeadHunter activity refresh")
					if err := s.RunHHRefreshOnce(ctx); err != nil {
						slog.Warn("scheduled activity refresh notice", "error", err)
					}
					lastHHRefreshTime = now
				}
			}

			// 4. Daily Digest check
			scheduleTime, _ := s.st.GetSetting(ctx, "schedule")
			if scheduleTime == "" {
				scheduleTime = "11:00"
			}
			var lastScheduledRun *time.Time
			if schedItem, err := s.st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil {
				lastScheduledRun = schedItem.LastRunAt
			}
			if s.isDue(now, scheduleTime, lastScheduledRun) {
				slog.Info("triggering scheduled daily digest pipeline", "target_time", scheduleTime)
				if err := s.RunPipelineOnce(ctx); err != nil {
					slog.Error("scheduled digest pipeline failed", "error", err)
				} else {
					_ = s.st.UpdateScheduleLastRun(ctx, "digest", now.UTC())
				}
			}
		}
	}
}

// Stop signals the scheduler background loop to terminate cleanly.
func (s *Scheduler) Stop() {
	close(s.stopChan)
}

func (s *Scheduler) isDue(now time.Time, targetHHMM string, lastScheduledRunAt *time.Time) bool {
	return IsTimeToRunDigest(now, targetHHMM, lastScheduledRunAt)
}

// IsTimeToRunDigest tests whether the current GMT+3 time matches targetHHMM and hasn't already run today.
func IsTimeToRunDigest(now time.Time, targetHHMM string, lastScheduledRunAt *time.Time) bool {
	parts := strings.Split(targetHHMM, ":")
	if len(parts) != 2 {
		return false
	}
	targetHour, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	targetMin, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil {
		return false
	}

	nowLocal := now.In(AppLocation)
	if nowLocal.Hour() != targetHour || nowLocal.Minute() != targetMin {
		return false
	}

	// Prevent running multiple times on the same calendar day in GMT+3
	if lastScheduledRunAt != nil {
		lastLocal := lastScheduledRunAt.In(AppLocation)
		if lastLocal.Year() == nowLocal.Year() && lastLocal.Month() == nowLocal.Month() && lastLocal.Day() == nowLocal.Day() {
			return false
		}
	}

	return true
}

// RunPipelineOnce executes the complete sequential pipeline: Filtering -> Ranking -> Digest -> Delivery.
func (s *Scheduler) RunPipelineOnce(ctx context.Context) error {
	slog.Info("running full sequential pipeline")

	// 1. Filtering phase
	filt := filter.New(s.st)
	normCtx, cancelNorm := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelNorm()

	proc, saved, err := filt.ProcessAllPending(normCtx, 100)
	if err != nil {
		slog.Warn("filter notice", "error", err)
	} else {
		slog.Info("filter phase completed", "processed_ads", proc, "saved_jobs", saved)
	}

	// 2. Ranking phase
	var since *time.Time
	if schedItem, err := s.st.GetScheduleTask(ctx, "digest"); err == nil && schedItem != nil && schedItem.LastRunAt != nil {
		since = schedItem.LastRunAt
	} else {
		t := time.Now().Add(-24 * time.Hour)
		since = &t
	}

	candidateJobs, err := s.st.GetJobsSince(ctx, since, 200)
	if err != nil {
		return fmt.Errorf("retrieve normalized jobs: %w", err)
	}

	if len(candidateJobs) == 0 {
		// Fallback to most recent jobs if no jobs in the interval (e.g. testing or initial run)
		candidateJobs, err = s.st.GetJobsSince(ctx, nil, 50)
		if err != nil {
			return fmt.Errorf("retrieve recent jobs: %w", err)
		}
	}

	if len(candidateJobs) == 0 {
		slog.Info("no jobs available for ranking and digest delivery")
		return nil
	}

	cls := rank.New(s.st)
	classCtx, cancelClass := context.WithTimeout(ctx, 10*time.Minute)
	defer cancelClass()

	scoredJobs, err := cls.RankJobs(classCtx, candidateJobs)
	if err != nil {
		return fmt.Errorf("rank jobs: %w", err)
	}
	slog.Info("ranking phase completed", "scored_count", len(scoredJobs))

	// 3. Digest formatting & Telegram Bot delivery
	customTmpl, _ := s.st.GetSetting(ctx, "digest_template")
	fullDigestText := digest.FormatFull(scoredJobs, customTmpl)
	tgDigestText := digest.Format(scoredJobs, customTmpl)

	botToken, _ := s.st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := s.st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" || chatIDStr == "" {
		slog.Warn("skipping digest telegram delivery: telegram bot credentials not configured in settings, saving to store")
		_, _ = s.st.SaveDigest(ctx, fullDigestText, "delivered")
		return nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		_, _ = s.st.SaveDigest(ctx, fullDigestText, "failed")
		return fmt.Errorf("parse telegram chat id %q: %w", chatIDStr, err)
	}

	tgBot := tgbot.NewBot(tgbot.BotConfig{
		Token:   botToken,
		BaseURL: s.cfg.TelegramBotBaseURL,
	})

	digestCtx, cancelDigest := context.WithTimeout(ctx, 60*time.Second)
	defer cancelDigest()

	if err := tgBot.SendMessage(digestCtx, chatID, tgDigestText, "HTML"); err != nil {
		_, _ = s.st.SaveDigest(ctx, fullDigestText, "failed")
		return fmt.Errorf("send daily digest: %w", err)
	}

	_, _ = s.st.SaveDigest(ctx, fullDigestText, "delivered")
	slog.Info("daily digest pipeline successfully finished and delivered")
	return nil
}

// RunFetchOnce triggers an on-demand feed fetch across Telegram channels and HeadHunter searches.
func (s *Scheduler) RunFetchOnce(ctx context.Context) error {
	slog.Info("starting on-demand feed ingestion")

	sessionPath := findSessionFile(s.cfg.ConfigDir)
	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")

	if appID == 0 {
		if val, err := s.st.GetSetting(ctx, "tg_api_id"); err == nil && val != "" {
			appID, _ = strconv.Atoi(val)
		}
	}
	if appHash == "" {
		if val, err := s.st.GetSetting(ctx, "tg_api_hash"); err == nil {
			appHash = val
		}
	}

	if sessionPath != "" {
		tgFetcher := tgfetch.NewFetcher(tgfetch.ClientConfig{
			AppID:       appID,
			AppHash:     appHash,
			SessionPath: sessionPath,
		})

		tgCtx, cancelTG := context.WithTimeout(ctx, 3*time.Minute)
		defer cancelTG()

		count, err := tgFetcher.FetchAllFolders(tgCtx, s.st, 50)
		if err != nil {
			slog.Warn("telegram fetch error", "error", err)
		} else {
			slog.Info("telegram feed ingestion completed", "new_messages", count)
		}
	}


	hhFetcher := headhunter.NewFetcher(headhunter.Config{})
	queries := []string{
		"product manager",
		"head of product",
		"маркетолог",
		"руководитель проектов",
		"директор по маркетингу",
	}

	hhCtx, cancelHH := context.WithTimeout(ctx, 3*time.Minute)
	defer cancelHH()

	hhCount, err := hhFetcher.FetchAllQueries(hhCtx, s.st, queries, 20)
	if err != nil {
		slog.Warn("headhunter fetch error", "error", err)
	} else {
		slog.Info("headhunter feed ingestion completed", "new_vacancies", hhCount)
	}

	return nil
}

// RunHHRaiseOnce executes the HeadHunter resume auto-raise action.
func (s *Scheduler) RunHHRaiseOnce(ctx context.Context) error {
	cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		slog.Warn("skipping HH raise: cookies not configured")
		return nil
	}

	raiseCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	session := browse.NewHumanSession(browse.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RaiseResumes(raiseCtx)
	if err != nil {
		return fmt.Errorf("hh raise resumes: %w", err)
	}

	slog.Info("scheduled HH resume raise finished", "discovered", res.Discovered, "actionable", res.Actionable, "raised", res.Raised)
	return nil
}

// RunHHRefreshOnce executes the HeadHunter candidate activity refresh simulation.
func (s *Scheduler) RunHHRefreshOnce(ctx context.Context) error {
	cookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		slog.Warn("skipping HH refresh: cookies not configured")
		return nil
	}

	targetPercentStr, _ := s.st.GetSetting(ctx, "hh_target_percent")
	targetPercent, _ := strconv.Atoi(targetPercentStr)
	if targetPercent <= 0 {
		targetPercent = 100
	}

	spreadMinutesStr, _ := s.st.GetSetting(ctx, "hh_spread_minutes")
	spreadMinutes, _ := strconv.Atoi(spreadMinutesStr)
	if spreadMinutes <= 0 {
		spreadMinutes = 15
	}

	var queries []string
	queriesJSON, _ := s.st.GetSetting(ctx, "hh_queries")
	if queriesJSON != "" {
		_ = json.Unmarshal([]byte(queriesJSON), &queries)
	}
	if len(queries) == 0 {
		queries = []string{"product manager", "маркетинг", "директор"}
	}

	refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	session := browse.NewHumanSession(browse.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RefreshActivity(refreshCtx, s.st, targetPercent, spreadMinutes, queries)
	if err != nil {
		return fmt.Errorf("hh refresh activity: %w", err)
	}

	slog.Info("scheduled HH activity refresh finished", "initial", res.InitialPercent, "final", res.FinalPercent, "visited", res.PagesVisited)
	return nil
}

func getRandomJitter(max time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64())
}

func findSessionFile(configDir string) string {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "tg_session.session"),
		filepath.Join(configDir, "telethon.session"),
		"/etc/jobstack/telegram.session",
		"/home/user/.config/jobstack/telegram.session",
	}

	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
