package cron

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/fetch"
	"jobstack/internal/filter"
	"jobstack/internal/hh"
	"jobstack/internal/pipeline"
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
		pipeline: pipeline.New(st, pipeline.Config{TelegramBotBaseURL: cfg.TelegramBotBaseURL}),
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
					runAt := time.Now().UTC()
					if err != nil {
						slog.Warn("background filter warning", "error", err)
						_ = s.st.RecordTaskRun(context.Background(), "filter", runAt, "error", err.Error(), 0)
					} else {
						status := "success"
						if saved == 0 {
							status = "warning"
						}
						_ = s.st.RecordTaskRun(context.Background(), "filter", runAt, status, fmt.Sprintf("сохранено %d из %d", saved, proc), saved)
						if proc > 0 {
							slog.Info("background filter processed pending ads", "processed", proc, "saved_jobs", saved)
						}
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
	res, err := s.pipeline.Run(ctx)
	now := time.Now().UTC()
	if err != nil {
		_ = s.st.RecordTaskRun(ctx, "digest", now, "error", err.Error(), 0)
		return err
	}
	status := "success"
	if !res.Delivered || res.ScoredJobs == 0 {
		status = "warning"
	}
	_ = s.st.RecordTaskRun(ctx, "digest", now, status, fmt.Sprintf("оценено %d вакансий", res.ScoredJobs), res.ScoredJobs)
	return nil
}

// RunFetchOnce triggers an on-demand feed fetch across Telegram channels and HeadHunter searches.
func (s *Scheduler) RunFetchOnce(ctx context.Context) error {
	slog.Info("starting on-demand feed ingestion")
	ing := fetch.New(s.st, fetch.Config{ConfigDir: s.cfg.ConfigDir})
	now := time.Now().UTC()

	tgCtx, cancelTG := context.WithTimeout(ctx, 3*time.Minute)
	tgCount, tgErr := ing.FetchTelegram(tgCtx, 50)
	cancelTG()
	if tgErr != nil {
		slog.Warn("telegram fetch error", "error", tgErr)
		_ = s.st.RecordTaskRun(ctx, "fetch_telegram", now, "error", tgErr.Error(), 0)
	} else {
		status := "success"
		if tgCount == 0 {
			status = "warning"
		}
		_ = s.st.RecordTaskRun(ctx, "fetch_telegram", now, status, fmt.Sprintf("+%d постов", tgCount), tgCount)
		slog.Info("telegram feed ingestion completed", "new_messages", tgCount)
	}

	hhCtx, cancelHH := context.WithTimeout(ctx, 3*time.Minute)
	hhCount, hhErr := ing.FetchHeadhunter(hhCtx, 20)
	cancelHH()
	if hhErr != nil {
		slog.Warn("headhunter fetch error", "error", hhErr)
		_ = s.st.RecordTaskRun(ctx, "fetch_headhunter", now, "error", hhErr.Error(), 0)
	} else {
		status := "success"
		if hhCount == 0 {
			status = "warning"
		}
		_ = s.st.RecordTaskRun(ctx, "fetch_headhunter", now, status, fmt.Sprintf("+%d вакансий", hhCount), hhCount)
		slog.Info("headhunter feed ingestion completed", "new_vacancies", hhCount)
	}

	webCtx, cancelWeb := context.WithTimeout(ctx, 3*time.Minute)
	webCount, webErr := ing.FetchCompanySites(webCtx)
	cancelWeb()
	if webErr != nil {
		slog.Warn("company sites fetch error", "error", webErr)
		_ = s.st.RecordTaskRun(ctx, "fetch_web", now, "error", webErr.Error(), 0)
	} else {
		status := "success"
		if webCount == 0 {
			status = "warning"
		}
		_ = s.st.RecordTaskRun(ctx, "fetch_web", now, status, fmt.Sprintf("+%d вакансий", webCount), webCount)
		slog.Info("company sites ingestion completed", "new_vacancies", webCount)
	}

	return nil
}

// RunHHRaiseOnce executes the HeadHunter resume auto-raise action.
func (s *Scheduler) RunHHRaiseOnce(ctx context.Context) error {
	automator := hh.New(s.st)

	raiseCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	res, err := automator.Raise(raiseCtx)
	if err != nil {
		return fmt.Errorf("hh raise resumes: %w", err)
	}
	if res == nil {
		slog.Warn("skipping HH raise: cookies not configured")
		return nil
	}

	slog.Info("scheduled HH resume raise finished", "discovered", res.Discovered, "actionable", res.Actionable, "raised", res.Raised)
	return nil
}

// RunHHRefreshOnce executes the HeadHunter candidate activity refresh simulation.
func (s *Scheduler) RunHHRefreshOnce(ctx context.Context) error {
	spreadMinutesStr, _ := s.st.GetSetting(ctx, "hh_spread_minutes")
	spreadMinutes, _ := strconv.Atoi(spreadMinutesStr)
	if spreadMinutes <= 0 {
		spreadMinutes = 15
	}

	automator := hh.New(s.st)

	refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	res, err := automator.Refresh(refreshCtx, spreadMinutes)
	if err != nil {
		return fmt.Errorf("hh refresh activity: %w", err)
	}
	if res == nil {
		slog.Warn("skipping HH refresh: cookies not configured")
		return nil
	}

	slog.Info("scheduled HH activity refresh finished", "initial", res.InitialPercent, "final", res.FinalPercent, "visited", res.PagesVisited)
	return nil
}

func getRandomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	return time.Duration(rand.N(int64(max)))
}
