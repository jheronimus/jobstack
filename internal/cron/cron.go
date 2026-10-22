package cron

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/tg"
)

// AppLocation defines the fixed GMT+3 timezone for Jobstack.
var AppLocation = time.FixedZone("GMT+3", 3*60*60)

// Config holds runtime configuration for the cron scheduler.
type Config struct {
	ConfigDir          string
	TelegramBotBaseURL string
	CheckInterval      time.Duration
}

// Scheduler coordinates background periodic ingestion, scheduled digest delivery, and HeadHunter automation.
type Scheduler struct {
	st       *db.Store
	cfg      Config
	disp     *Dispatcher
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
		disp:     NewDispatcher(st, cfg),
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

	lastTGTime := time.Time{}
	lastHHTime := time.Time{}
	lastHHRaiseTime := time.Time{}

	if item, err := s.st.GetScheduleTask(ctx, TaskTelegram); err == nil && item != nil && item.LastRunAt != nil {
		lastTGTime = *item.LastRunAt
	}
	if item, err := s.st.GetScheduleTask(ctx, TaskHeadHunter); err == nil && item != nil && item.LastRunAt != nil {
		lastHHTime = *item.LastRunAt
	}
	if item, err := s.st.GetScheduleTask(ctx, TaskHHRaise); err == nil && item != nil && item.LastRunAt != nil {
		lastHHRaiseTime = *item.LastRunAt
	}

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

			// 1. Periodic TG & HH runs (every 1 hour, staggered to avoid LLM contention)
			if time.Since(lastTGTime) >= 1*time.Hour && !s.disp.IsRunning(TaskHeadHunter) {
				slog.Info("triggering periodic telegram pipeline")
				if err := s.disp.Trigger(TaskTelegram); err == nil {
					lastTGTime = now
				}
			}
			if time.Since(lastHHTime) >= 1*time.Hour && !s.disp.IsRunning(TaskTelegram) {
				slog.Info("triggering periodic headhunter pipeline")
				if err := s.disp.Trigger(TaskHeadHunter); err == nil {
					lastHHTime = now
				}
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
				slog.Info("triggering scheduled daily digest delivery", "target_time", scheduleTime)
				if err := s.disp.Run(ctx, TaskDigest); err != nil {
					slog.Error("scheduled digest delivery failed", "error", err)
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
	pending, err := s.st.GetPendingDigest(ctx)
	if err != nil || pending == nil {
		return false, err
	}

	botToken, _ := s.st.GetSetting(ctx, "telegram_token")
	chatIDStr, _ := s.st.GetSetting(ctx, "telegram_chat_id")
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if chatIDStr == "" {
		chatIDStr = os.Getenv("TELEGRAM_RECIPIENT")
	}

	if botToken == "" || chatIDStr == "" {
		_ = s.st.UpdateDigestStatus(ctx, pending.ID, "delivered")
		return true, nil
	}

	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		return false, err
	}

	client := tg.NewWithBaseURL(s.cfg.TelegramBotBaseURL, botToken, chatID)
	health, _ := client.CheckHealth(ctx)
	if !health.IsHealthy {
		return false, nil
	}

	slog.Info("telegram proxy healthy, delivering pending digest", "digest_id", pending.ID)
	chunks := digest.SplitTextChunks(pending.DigestText)
	for _, chunk := range chunks {
		if err := client.Send(ctx, chunk); err != nil {
			return false, err
		}
	}

	_ = s.st.UpdateDigestStatus(ctx, pending.ID, "delivered")
	now := time.Now().UTC()
	_ = s.st.UpdateScheduleLastRun(ctx, "digest", now)
	_ = s.st.RecordTaskRun(ctx, "digest", now, "success", "доставлен отложенный дайджест", 1)
	return true, nil
}

func getRandomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	return time.Duration(rand.N(int64(max)))
}
