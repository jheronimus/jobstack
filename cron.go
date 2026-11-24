package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// AppLocation defines the fixed GMT+3 timezone for Jobstack.
	AppLocation = time.FixedZone("GMT+3", 3*60*60)

	// ErrTaskAlreadyRunning is returned when a task is currently executing.
	ErrTaskAlreadyRunning = errors.New("task already running")
	// ErrUnknownTask is returned when an unrecognized task name is requested.
	ErrUnknownTask = errors.New("unknown task")
)

const (
	TaskTelegram   = "tg"
	TaskHeadHunter = "hh"
	TaskDigest     = "digest"
	TaskHHRaise    = "hh_raise"
)

// CronConfig holds runtime configuration for the cron scheduler.
type CronConfig struct {
	ConfigDir          string
	TelegramBotBaseURL string
	CheckInterval      time.Duration
}

// Scheduler coordinates background periodic ingestion, scheduled digest delivery, and HeadHunter automation.
type Scheduler struct {
	st       *Store
	cfg      CronConfig
	disp     *Dispatcher
	stopChan chan struct{}
}

// NewScheduler creates a new Scheduler instance.
func NewScheduler(st *Store, cfg CronConfig) *Scheduler {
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
				if err := s.disp.Trigger(ctx, TaskTelegram); err == nil {
					lastTGTime = now
				}
			}
			if time.Since(lastHHTime) >= 1*time.Hour && !s.disp.IsRunning(TaskTelegram) {
				slog.Info("triggering periodic headhunter pipeline")
				if err := s.disp.Trigger(ctx, TaskHeadHunter); err == nil {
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
					_ = s.disp.Trigger(ctx, TaskHHRaise)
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

// ParseScheduleHHMM parses an "HH:MM" schedule string into hour and minute.
func ParseScheduleHHMM(hhmm string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid schedule format %q, expected HH:MM", hhmm)
	}
	targetHour, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	targetMin, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || targetHour < 0 || targetHour > 23 || targetMin < 0 || targetMin > 59 {
		return 0, 0, fmt.Errorf("invalid time in schedule %q", hhmm)
	}
	return targetHour, targetMin, nil
}

// IsTimeToRunDigest tests whether the current GMT+3 time is at or past targetHHMM and hasn't already run today.
func IsTimeToRunDigest(now time.Time, targetHHMM string, lastScheduledRunAt *time.Time) bool {
	targetHour, targetMin, err := ParseScheduleHHMM(targetHHMM)
	if err != nil {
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

	client := NewTGClientWithBaseURL(s.cfg.TelegramBotBaseURL, botToken, chatID)
	health, _ := client.CheckHealth(ctx)
	if !health.IsHealthy {
		return false, nil
	}

	slog.Info("telegram proxy healthy, delivering pending digest", "digest_id", pending.ID)
	chunks := SplitTextChunks(pending.DigestText)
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

// Dispatcher coordinates background task execution with per-task mutual exclusion.
type Dispatcher struct {
	st  *Store
	cfg CronConfig

	mu      sync.Mutex
	running map[string]bool
	pipeMu  sync.Mutex // serializes AI ingestion pipelines to prevent LLM contention
	wg      sync.WaitGroup
}

// NewDispatcher initializes a unified task dispatcher.
func NewDispatcher(st *Store, cfg CronConfig) *Dispatcher {
	return &Dispatcher{
		st:      st,
		cfg:     cfg,
		running: make(map[string]bool),
	}
}

// IsRunning reports whether the named task is currently executing.
func (d *Dispatcher) IsRunning(taskName string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running[taskName]
}

// Wait blocks until all background tasks started via Trigger have exited.
func (d *Dispatcher) Wait() {
	d.wg.Wait()
}

// Trigger starts the named task in a background goroutine if not already running.
func (d *Dispatcher) Trigger(ctx context.Context, taskName string) error {
	d.mu.Lock()
	if d.running[taskName] {
		d.mu.Unlock()
		return ErrTaskAlreadyRunning
	}
	d.running[taskName] = true
	d.mu.Unlock()

	d.wg.Go(func() {
		defer func() {
			d.mu.Lock()
			delete(d.running, taskName)
			d.mu.Unlock()
		}()

		if err := d.execute(ctx, taskName); err != nil && !errors.Is(err, ErrTaskAlreadyRunning) {
			slog.Error("dispatched task failed", "task", taskName, "error", err)
		}
	})
	return nil
}

// Run executes the named task synchronously under mutual exclusion.
func (d *Dispatcher) Run(ctx context.Context, taskName string) error {
	d.mu.Lock()
	if d.running[taskName] {
		d.mu.Unlock()
		return ErrTaskAlreadyRunning
	}
	d.running[taskName] = true
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		delete(d.running, taskName)
		d.mu.Unlock()
	}()

	return d.execute(ctx, taskName)
}

func (d *Dispatcher) execute(ctx context.Context, taskName string) error {
	switch taskName {
	case TaskTelegram:
		return d.runTelegram(ctx)
	case TaskHeadHunter:
		return d.runHeadHunter(ctx)
	case TaskDigest:
		return d.runDigest(ctx)
	case TaskHHRaise:
		_, err := d.RunHHRaise(ctx)
		return err
	default:
		return fmt.Errorf("%w: %s", ErrUnknownTask, taskName)
	}
}

func (d *Dispatcher) runIngestionPipeline(ctx context.Context, taskName string, runFn func(ctx context.Context) (int, error)) error {
	d.pipeMu.Lock()
	defer d.pipeMu.Unlock()
	defer func() {
		unloadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		UnloadModels(unloadCtx, d.st)
	}()

	slog.Info("starting pipeline run", "task", taskName)
	taskCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	count, err := runFn(taskCtx)
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer recordCancel()
	if err != nil {
		slog.Warn("pipeline error", "task", taskName, "error", err)
		status := "error"
		msg := err.Error()
		if count > 0 {
			status = "warning"
			msg = fmt.Sprintf("+%d вакансий (%s)", count, err.Error())
		}
		_ = d.st.RecordTaskRun(recordCtx, taskName, now, status, msg, count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(recordCtx, taskName, now, status, fmt.Sprintf("+%d вакансий", count), count)
	slog.Info("pipeline completed", "task", taskName, "new_jobs", count)
	return nil
}

func (d *Dispatcher) runTelegram(ctx context.Context) error {
	return d.runIngestionPipeline(ctx, TaskTelegram, func(taskCtx context.Context) (int, error) {
		return NewTGEngine(d.st, d.cfg.ConfigDir).Run(taskCtx, 20, nil)
	})
}

func (d *Dispatcher) runHeadHunter(ctx context.Context) error {
	return d.runIngestionPipeline(ctx, TaskHeadHunter, func(taskCtx context.Context) (int, error) {
		return NewHHEngine(d.st).Run(taskCtx)
	})
}

func (d *Dispatcher) runDigest(ctx context.Context) error {
	slog.Info("running digest build and delivery")
	count, err := BuildAndDeliver(ctx, d.st, nil, d.cfg.TelegramBotBaseURL)
	now := time.Now().UTC()
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		_ = d.st.RecordTaskRun(recordCtx, TaskDigest, now, "error", err.Error(), count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(recordCtx, TaskDigest, now, status, fmt.Sprintf("включено %d вакансий", count), count)
	return nil
}

// RunHHRaise executes HeadHunter resume auto-raise action under mutual exclusion.
func (d *Dispatcher) RunHHRaise(ctx context.Context) (*RaiseResult, error) {
	cookies, _ := d.st.GetSetting(ctx, "hh_cookies")
	cookies = strings.TrimSpace(cookies)
	if cookies == "" {
		slog.Warn("skipping HH raise: cookies not configured")
		return nil, nil
	}

	taskCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	res, err := NewHHClient(cookies).RaiseCVs(taskCtx)
	now := time.Now().UTC()
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer recordCancel()
	if err != nil {
		if errors.Is(err, ErrSessionExpired) {
			_ = d.st.RecordTaskRun(recordCtx, TaskHHRaise, now, "warning", "Сессия истекла (обновите cookies)", 0)
			return nil, nil
		}
		_ = d.st.RecordTaskRun(recordCtx, TaskHHRaise, now, "error", err.Error(), 0)
		return nil, fmt.Errorf("hh raise resumes: %w", err)
	}
	if res == nil {
		return nil, nil
	}
	status := "success"
	if res.Actionable > 0 && res.Raised == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(recordCtx, TaskHHRaise, now, status, res.Message, res.Raised)
	slog.Info("HH resume raise finished", "discovered", res.Discovered, "actionable", res.Actionable, "raised", res.Raised)
	return res, nil
}
