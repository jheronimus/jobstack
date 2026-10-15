package cron

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"jobstack/internal/clean"
	"jobstack/internal/db"
	"jobstack/internal/fetch"
	"jobstack/internal/hh"
	"jobstack/internal/pipeline"
	"jobstack/internal/rank"
)

var (
	// ErrTaskAlreadyRunning is returned when a task is currently executing.
	ErrTaskAlreadyRunning = errors.New("task already running")
	// ErrUnknownTask is returned when an unrecognized task name is requested.
	ErrUnknownTask = errors.New("unknown task")
)

const (
	TaskFetchTelegram   = "fetch_telegram"
	TaskFetchHeadHunter = "fetch_headhunter"
	TaskFilter          = "filter"
	TaskRank            = "rank"
	TaskDigest          = "digest"
	TaskHHRaise         = "hh_raise"
)

// Dispatcher coordinates background task execution with per-task mutual exclusion.
type Dispatcher struct {
	st       *db.Store
	cfg      Config
	pipeline *pipeline.Pipeline

	mu      sync.Mutex
	running map[string]bool
}

// NewDispatcher initializes a unified task dispatcher.
func NewDispatcher(st *db.Store, cfg Config, p *pipeline.Pipeline) *Dispatcher {
	return &Dispatcher{
		st:       st,
		cfg:      cfg,
		pipeline: p,
		running:  make(map[string]bool),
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
	d.mu.Unlock()

	go func() {
		ctx := context.Background()
		if err := d.Run(ctx, taskName); err != nil && !errors.Is(err, ErrTaskAlreadyRunning) {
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

	switch taskName {
	case TaskFetchTelegram:
		return d.runFetchTelegram(ctx)
	case TaskFetchHeadHunter:
		return d.runFetchHeadHunter(ctx)
	case TaskFilter:
		return d.runFilter(ctx)
	case TaskRank:
		return d.runRank(ctx)
	case TaskDigest:
		return d.runDigest(ctx)
	case TaskHHRaise:
		_, err := d.RunHHRaise(ctx)
		return err
	default:
		return fmt.Errorf("%w: %s", ErrUnknownTask, taskName)
	}
}

func (d *Dispatcher) runFetchTelegram(ctx context.Context) error {
	slog.Info("starting telegram feed ingestion")
	ing := fetch.New(d.st, fetch.Config{ConfigDir: d.cfg.ConfigDir})
	taskCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	count, err := ing.FetchTelegram(taskCtx, 50)
	if err != nil {
		slog.Warn("telegram fetch error", "error", err)
		msg := err.Error()
		if count > 0 {
			msg = fmt.Sprintf("+%d постов (прервано: %v)", count, err)
		}
		_ = d.st.RecordTaskRun(context.Background(), TaskFetchTelegram, now, "error", msg, count)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskFetchTelegram, now, status, fmt.Sprintf("+%d постов", count), count)
	slog.Info("telegram feed ingestion completed", "new_messages", count)
	return nil
}

func (d *Dispatcher) runFetchHeadHunter(ctx context.Context) error {
	slog.Info("starting headhunter search ingestion")
	ing := fetch.New(d.st, fetch.Config{ConfigDir: d.cfg.ConfigDir})
	taskCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	count, err := ing.FetchHeadhunter(taskCtx, 20)
	if err != nil {
		slog.Warn("headhunter fetch error", "error", err)
		_ = d.st.RecordTaskRun(context.Background(), TaskFetchHeadHunter, now, "error", err.Error(), 0)
		return err
	}
	status := "success"
	if count == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskFetchHeadHunter, now, status, fmt.Sprintf("+%d вакансий", count), count)
	slog.Info("headhunter feed ingestion completed", "new_vacancies", count)
	return nil
}

func (d *Dispatcher) runFilter(ctx context.Context) error {
	cleaner := clean.New(d.st)
	taskCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	proc, saved, err := cleaner.ProcessAllPending(taskCtx, 100)
	now := time.Now().UTC()
	if err != nil {
		slog.Warn("filter error", "error", err)
		_ = d.st.RecordTaskRun(context.Background(), TaskFilter, now, "error", err.Error(), 0)
		return err
	}
	status := "success"
	if saved == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskFilter, now, status, fmt.Sprintf("сохранено %d из %d", saved, proc), saved)
	if proc > 0 {
		slog.Info("filter processed pending ads", "processed", proc, "saved_jobs", saved)
	}
	return nil
}

func (d *Dispatcher) runRank(ctx context.Context) error {
	cls := rank.New(d.st)
	taskCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	proc, scored, err := cls.BackfillUnrankedJobs(taskCtx, 50)
	now := time.Now().UTC()
	if err != nil {
		slog.Error("ranking backfill failed", "error", err)
		_ = d.st.RecordTaskRun(context.Background(), TaskRank, now, "error", err.Error(), 0)
		return err
	}
	slog.Info("ranking backfill completed", "processed", proc, "scored", scored)
	status := "success"
	if scored == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskRank, now, status, fmt.Sprintf("оценено %d из %d", scored, proc), scored)
	return nil
}

func (d *Dispatcher) runDigest(ctx context.Context) error {
	slog.Info("running digest pipeline")
	taskCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	res, err := d.pipeline.Run(taskCtx)
	now := time.Now().UTC()
	if err != nil {
		if pending, pErr := d.st.GetPendingDigest(context.Background()); pErr == nil && pending != nil {
			_ = d.st.RecordTaskRun(context.Background(), TaskDigest, now, "warning", "дайджест подготовлен, ожидает прокси для отправки", res.ScoredJobs)
			return nil
		}
		_ = d.st.RecordTaskRun(context.Background(), TaskDigest, now, "error", err.Error(), 0)
		return err
	}
	status := "success"
	if !res.Delivered || res.ScoredJobs == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskDigest, now, status, fmt.Sprintf("оценено %d вакансий", res.ScoredJobs), res.ScoredJobs)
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

	res, err := hh.Raise(taskCtx, cookies)
	now := time.Now().UTC()
	if err != nil {
		_ = d.st.RecordTaskRun(context.Background(), TaskHHRaise, now, "error", err.Error(), 0)
		return nil, fmt.Errorf("hh raise resumes: %w", err)
	}
	if res == nil {
		return nil, nil
	}
	status := "success"
	if res.Raised == 0 {
		status = "warning"
	}
	_ = d.st.RecordTaskRun(context.Background(), TaskHHRaise, now, status, res.Message, res.Raised)
	slog.Info("HH resume raise finished", "discovered", res.Discovered, "actionable", res.Actionable, "raised", res.Raised)
	return res, nil
}
