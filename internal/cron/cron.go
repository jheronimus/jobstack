package cron

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/pipeline"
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
	pipeline *pipeline.Pipeline
	disp     *Dispatcher
	stopChan chan struct{}
}

// New creates a new Scheduler instance.
func New(st *db.Store, cfg Config) *Scheduler {
	if cfg.CheckInterval == 0 {
		cfg.CheckInterval = 1 * time.Minute
	}
	p := pipeline.New(st, pipeline.Config{TelegramBotBaseURL: cfg.TelegramBotBaseURL})
	return &Scheduler{
		st:       st,
		cfg:      cfg,
		pipeline: p,
		disp:     NewDispatcher(st, cfg, p),
		stopChan: make(chan struct{}),
	}
}

// Dispatcher returns the scheduler's underlying task dispatcher.
func (s *Scheduler) Dispatcher() *Dispatcher {
	return s.disp
}

// Start launches the background ticker loop.
func (s *Scheduler) Start(ctx context.Context) {
	slog.Info("starting background cron scheduler", "check_interval", s.cfg.CheckInterval)
	ticker := time.NewTicker(s.cfg.CheckInterval)
	defer ticker.Stop()

	lastFetchTime := time.Time{}
	lastFilterTime := time.Time{}
	lastHHRaiseTime := time.Time{}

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

			// 0. Catchup: If Telegram proxy is healthy, deliver any pending digest
			if delivered, err := s.DeliverPendingDigestIfReady(ctx); delivered {
				slog.Info("catchup delivered pending digest")
			} else if err != nil {
				slog.Warn("catchup delivery notice", "error", err)
			}

			// 1. Hourly ingestion (Telegram channels + HeadHunter search)
			if time.Since(lastFetchTime) >= 1*time.Hour {
				slog.Info("triggering periodic feed fetch")
				_ = s.disp.Trigger(TaskFetchTelegram)
				_ = s.disp.Trigger(TaskFetchHeadHunter)
				lastFetchTime = now
			}

			// Periodic background filtering of pending raw ads
			if time.Since(lastFilterTime) >= 2*time.Minute {
				_ = s.disp.Trigger(TaskFilter)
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
					_ = s.disp.Trigger(TaskHHRaise)
					lastHHRaiseTime = now
				}
			}

			// 3. Daily Digest check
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
				if err := s.disp.Run(ctx, TaskDigest); err != nil {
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

// IsTimeToRunDigest tests whether the current GMT+3 time is at or past targetHHMM and hasn't already run today.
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
	targetToday := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), targetHour, targetMin, 0, 0, AppLocation)
	if nowLocal.Before(targetToday) {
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

// DeliverPendingDigestIfReady checks proxy reachability and delivers any pending digest.
func (s *Scheduler) DeliverPendingDigestIfReady(ctx context.Context) (bool, error) {
	tgHealth := tgbot.CheckHealth(ctx, s.cfg.TelegramBotBaseURL)
	if !tgHealth.IsHealthy {
		return false, nil
	}
	pending, err := s.st.GetPendingDigest(ctx)
	if err != nil || pending == nil {
		return false, err
	}
	slog.Info("telegram proxy healthy, delivering pending digest", "digest_id", pending.ID)
	if err := s.pipeline.DeliverPendingDigest(ctx, pending); err != nil {
		return false, err
	}
	now := time.Now().UTC()
	_ = s.st.UpdateScheduleLastRun(ctx, "digest", now)
	_ = s.st.RecordTaskRun(ctx, "digest", now, "success", "доставлен отложенный дайджест", 1)
	return true, nil
}

// RunPipelineOnce executes the complete sequential pipeline: Filtering -> Ranking -> Digest -> Delivery.
func (s *Scheduler) RunPipelineOnce(ctx context.Context) error {
	return s.disp.Run(ctx, TaskDigest)
}

// RunFetchOnce triggers an on-demand feed fetch across Telegram channels and HeadHunter searches.
func (s *Scheduler) RunFetchOnce(ctx context.Context) error {
	_ = s.disp.Run(ctx, TaskFetchTelegram)
	return s.disp.Run(ctx, TaskFetchHeadHunter)
}

// RunHHRaiseOnce executes the HeadHunter resume auto-raise action.
func (s *Scheduler) RunHHRaiseOnce(ctx context.Context) error {
	_, err := s.disp.RunHHRaise(ctx)
	return err
}

func getRandomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	return time.Duration(rand.N(int64(max)))
}
