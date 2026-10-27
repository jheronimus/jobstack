package cron

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/hh"
	"jobstack/internal/tg"
)

var (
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

	// Legacy aliases
	TaskFetchTelegram   = "fetch_telegram"
	TaskFetchHeadHunter = "fetch_headhunter"
	TaskFilter          = "filter"
	TaskRank            = "rank"
)

// Dispatcher coordinates background task execution with per-task mutual exclusion.
type Dispatcher struct {
	st  *db.Store
	cfg Config

	mu      sync.Mutex
	running map[string]bool
	pipeMu  sync.Mutex // serializes AI ingestion pipelines to prevent LLM contention
}

// NewDispatcher initializes a unified task dispatcher.
func NewDispatcher(st *db.Store, cfg Config) *Dispatcher {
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

// Trigger starts the named task in a background goroutine if not already running.
func (d *Dispatcher) Trigger(taskName string) error {
	d.mu.Lock()
	if d.running[taskName] {
		d.mu.Unlock()
		return ErrTaskAlreadyRunning
	}
	d.running[taskName] = true
	d.mu.Unlock()

	go func() {
		defer func() {
			d.mu.Lock()
			delete(d.running, taskName)
			d.mu.Unlock()
		}()

		ctx := context.Background()
		if err := d.execute(ctx, taskName); err != nil && !errors.Is(err, ErrTaskAlreadyRunning) {
			slog.Error("dispatched task failed", "task", taskName, "error", err)
		}
	}()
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
	case TaskTelegram, TaskFetchTelegram:
		return d.runTelegram(ctx)
	case TaskHeadHunter, TaskFetchHeadHunter:
		return d.runHeadHunter(ctx)
	case TaskDigest:
		return d.runDigest(ctx)
	case TaskHHRaise:
		_, err := d.RunHHRaise(ctx)
		return err
	case TaskFilter, TaskRank:
		slog.Info("task superseded by vertical pipeline", "task", taskName)
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrUnknownTask, taskName)
	}
}

func (d *Dispatcher) runTelegram(ctx context.Context) error {
	d.pipeMu.Lock()
	defer d.pipeMu.Unlock()

	slog.Info("starting telegram pipeline run")
	eng := tg.NewEngine(d.st, d.cfg.ConfigDir)
	taskCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	count, err := eng.Run(taskCtx, 20)
	if err != nil {
		slog.Warn("telegram pipeline error", "error", err)
		status := "error"
		msg := err.Error()
		if count > 0 {
			status = "warning"
			msg = fmt.Sprintf("+%d вакансий (%s)", count, err.Error())
		}
		_ = d.st.RecordTaskRun(context.Background(), TaskTelegram, now, status, msg, count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskTelegram, now, status, fmt.Sprintf("+%d вакансий", count), count)
	slog.Info("telegram pipeline completed", "new_jobs", count)
	return nil
}

func (d *Dispatcher) runHeadHunter(ctx context.Context) error {
	d.pipeMu.Lock()
	defer d.pipeMu.Unlock()

	slog.Info("starting headhunter pipeline run")
	eng := hh.NewEngine(d.st)
	taskCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	count, err := eng.Run(taskCtx, 20)
	if err != nil {
		slog.Warn("headhunter pipeline error", "error", err)
		status := "error"
		msg := err.Error()
		if count > 0 {
			status = "warning"
			msg = fmt.Sprintf("+%d вакансий (%s)", count, err.Error())
		}
		_ = d.st.RecordTaskRun(context.Background(), TaskHeadHunter, now, status, msg, count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskHeadHunter, now, status, fmt.Sprintf("+%d вакансий", count), count)
	slog.Info("headhunter pipeline completed", "new_jobs", count)
	return nil
}

func (d *Dispatcher) runDigest(ctx context.Context) error {
	slog.Info("running digest build and delivery")
	count, err := digest.BuildAndDeliver(ctx, d.st, nil, d.cfg.TelegramBotBaseURL)
	now := time.Now().UTC()
	if err != nil {
		_ = d.st.RecordTaskRun(context.Background(), TaskDigest, now, "error", err.Error(), count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskDigest, now, status, fmt.Sprintf("включено %d вакансий", count), count)
	return nil
}

// RunHHRaise executes HeadHunter resume auto-raise action under mutual exclusion.
func (d *Dispatcher) RunHHRaise(ctx context.Context) (*hh.RaiseResult, error) {
	cookies, _ := d.st.GetSetting(ctx, "hh_cookies")
	cookies = strings.TrimSpace(cookies)
	if cookies == "" {
		slog.Warn("skipping HH raise: cookies not configured")
		return nil, nil
	}

	taskCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	res, err := hh.New(cookies).RaiseCVs(taskCtx)
	now := time.Now().UTC()
	if err != nil {
		if errors.Is(err, hh.ErrSessionExpired) {
			_ = d.st.RecordTaskRun(context.Background(), TaskHHRaise, now, "warning", "Сессия истекла (обновите cookies)", 0)
			return nil, nil
		}
		_ = d.st.RecordTaskRun(context.Background(), TaskHHRaise, now, "error", err.Error(), 0)
		return nil, fmt.Errorf("hh raise resumes: %w", err)
	}
	if res == nil {
		return nil, nil
	}
	status := "success"
	if res.Actionable > 0 && res.Raised == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskHHRaise, now, status, res.Message, res.Raised)
	slog.Info("HH resume raise finished", "discovered", res.Discovered, "actionable", res.Actionable, "raised", res.Raised)
	return res, nil
}
