package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"jobstack/internal/cron"
	"jobstack/internal/db"
	"jobstack/internal/rank"
	"jobstack/internal/server"
)

const version = "1.0.0 (go-rewrite)"

func main() {
	statusFlag := flag.Bool("status", false, "Print database stats and exit")
	digestFlag := flag.Bool("digest", false, "Trigger one-off digest pipeline execution and exit")
	rankFlag := flag.Bool("rank", false, "Backfill ranking for all unranked legacy jobs and exit")
	versionFlag := flag.Bool("version", false, "Print daemon version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("jobstack version %s\n", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	dataDir := cmp.Or(os.Getenv("JOBSTACK_DATA_DIR"), "/var/lib/jobstack")
	configDir := cmp.Or(os.Getenv("JOBSTACK_CONFIG_DIR"), "/etc/jobstack")
	port := cmp.Or(os.Getenv("JOBSTACK_PORT"), "8000")
	host := cmp.Or(os.Getenv("JOBSTACK_HOST"), "0.0.0.0")

	if *statusFlag {
		printStatus(dataDir)
		return
	}

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		slog.Error("failed to create data dir", "path", dataDir, "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dbPath := filepath.Join(dataDir, "jobstack.db")
	slog.Info("opening database store", "path", dbPath)
	st, err := db.Open(ctx, dbPath)
	if err != nil {
		slog.Error("failed to open database store", "error", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	if *rankFlag {
		slog.Info("starting ranking backfill for unranked jobs")
		cls := rank.New(st)
		unrankedCount, _ := st.CountUnrankedJobs(ctx)
		slog.Info("unranked jobs found", "count", unrankedCount)
		proc, scored, err := cls.BackfillUnrankedJobs(ctx, 50)
		if err != nil {
			slog.Error("backfill ranking failed", "error", err, "processed", proc, "scored", scored)
			os.Exit(1)
		}
		slog.Info("backfill ranking completed successfully", "total_processed", proc, "matching_scored", scored)
		return
	}

	sched := cron.New(st, cron.Config{
		ConfigDir: configDir,
	})

	if *digestFlag {
		slog.Info("running one-off digest pipeline")
		if err := sched.RunPipelineOnce(ctx); err != nil {
			slog.Error("digest pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("digest pipeline completed")
		return
	}

	// Daemon mode: WebUI and Background Scheduler
	go sched.Start(ctx)
	defer sched.Stop()

	webServer := server.New(st, server.Config{
		ConfigDir: configDir,
	})

	serverAddr := fmt.Sprintf("%s:%s", host, port)
	httpServer := &http.Server{
		Addr:         serverAddr,
		Handler:      webServer,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		slog.Info("starting WebUI server", "addr", serverAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("HTTP server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutdown signal received")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}

	slog.Info("jobstack daemon stopped cleanly")
}

func printStatus(dataDir string) {
	dbPath := filepath.Join(dataDir, "jobstack.db")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	st, err := db.Open(ctx, dbPath)
	if err != nil {
		fmt.Printf("Jobstack daemon status: error opening store (%v)\n", err)
		return
	}
	defer func() { _ = st.Close() }()

	settings, err := st.GetAllSettings(ctx)
	if err != nil {
		fmt.Printf("Jobstack daemon status: ok (store error: %v)\n", err)
		return
	}
	jobsCount, _ := st.CountJobs(ctx)
	unrankedCount, _ := st.CountUnrankedJobs(ctx)
	pending, _ := st.GetPendingRawAds(ctx, 5000)
	fmt.Printf("Jobstack daemon status: ok (version: %s, configured settings: %d, pending ads: %d, normalized jobs: %d, unranked jobs: %d)\n",
		version, len(settings), len(pending), jobsCount, unrankedCount)
}
