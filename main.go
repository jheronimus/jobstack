package main

import (
	"cmp"
	"context"
	"encoding/json"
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
	"jobstack/internal/digest"
	"jobstack/internal/hh"
	"jobstack/internal/mcp"
	"jobstack/internal/server"
	"jobstack/internal/tg"
)

const version = "1.0.0 (go-rewrite)"

func main() {
	statusFlag := flag.Bool("status", false, "Print database stats and exit")
	digestFlag := flag.Bool("digest", false, "Trigger one-off digest pipeline execution and exit")
	digestSinceFlag := flag.String("digest-since", "", "Lower cutoff timestamp (RFC3339) for digest vacancies (e.g. 2026-10-14T11:00:00+03:00)")
	digestUntilFlag := flag.String("digest-until", "", "Upper cutoff timestamp (RFC3339) for digest vacancies (e.g. 2026-10-15T11:00:00+03:00)")
	reprocessSinceFlag := flag.String("reprocess-since", "", "Reprocess raw ads published after timestamp (RFC3339)")
	reprocessUntilFlag := flag.String("reprocess-until", "", "Reprocess raw ads published before timestamp (RFC3339)")
	tgFlag := flag.Bool("tg", false, "Run Telegram ingestion, cleaning, and ranking once and exit")
	hhFlag := flag.Bool("hh", false, "Run HeadHunter search, cleaning, and ranking once and exit")
	filterFlag := flag.Bool("filter", false, "Deprecated: alias for -tg")
	rankFlag := flag.Bool("rank", false, "Deprecated: no-op")
	mcpFlag := flag.Bool("mcp", false, "Run Model Context Protocol (MCP) server over stdio and exit")
	searchHHFlag := flag.String("search-hh", "", "Search HeadHunter live vacancies, print JSON results to stdout and exit")
	channelsFlag := flag.Bool("channels", false, "List all subscribed Telegram channels and groups and exit")
	leaveChannelFlag := flag.Int64("leave-channel", 0, "Leave a Telegram channel or group by ID and exit")
	versionFlag := flag.Bool("version", false, "Print daemon version and exit")

	// Support subcommand syntax: jobstack mcp
	isMCPMode := len(os.Args) > 1 && os.Args[1] == "mcp"
	if !isMCPMode {
		flag.Parse()
		isMCPMode = *mcpFlag
	}

	if *versionFlag {
		fmt.Printf("jobstack version %s\n", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	defaultDataDir := "/var/lib/jobstack"
	defaultConfigDir := "/etc/jobstack"
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" && os.Geteuid() != 0 {
		if _, err := os.Stat("/var/lib/jobstack"); err != nil {
			defaultDataDir = filepath.Join(homeDir, ".local", "share", "jobstack")
			defaultConfigDir = filepath.Join(homeDir, ".config", "jobstack")
		}
	}

	dataDir := cmp.Or(os.Getenv("JOBSTACK_DATA_DIR"), defaultDataDir)
	configDir := cmp.Or(os.Getenv("JOBSTACK_CONFIG_DIR"), defaultConfigDir)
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

	var st *db.Store
	var err error
	if isMCPMode || *searchHHFlag != "" {
		st, err = db.OpenReadOnly(ctx, dbPath)
	} else {
		st, err = db.Open(ctx, dbPath)
		if err == nil {
			if initErr := st.InitSchema(ctx); initErr != nil {
				slog.Error("failed to initialize database schema", "error", initErr)
				os.Exit(1)
			}
		}
	}
	if err != nil {
		slog.Error("failed to open database store", "error", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	if *searchHHFlag != "" {
		cookies, _ := st.GetSetting(ctx, "hh_cookies")
		client := hh.New(cookies)
		jobs, err := client.Search(ctx, *searchHHFlag, 20)
		if err != nil {
			slog.Error("search failed", "error", err)
			os.Exit(1)
		}
		var items []mcp.JobItem
		for _, j := range jobs {
			salStr := ""
			if j.SalaryMin > 0 && j.SalaryMax > 0 {
				salStr = fmt.Sprintf("%d – %d %s", j.SalaryMin, j.SalaryMax, j.SalaryCurrency)
			} else if j.SalaryMin > 0 {
				salStr = fmt.Sprintf("от %d %s", j.SalaryMin, j.SalaryCurrency)
			} else if j.SalaryMax > 0 {
				salStr = fmt.Sprintf("до %d %s", j.SalaryMax, j.SalaryCurrency)
			}
			items = append(items, mcp.JobItem{
				ID:          "hh:" + j.ID,
				Title:       j.Title,
				Company:     j.Employer,
				Location:    j.Location,
				Salary:      salStr,
				URL:         j.URL,
				Description: j.Description,
			})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(items)
		return
	}

	if isMCPMode {
		slog.Info("starting MCP stdio server")
		mcpServer := mcp.NewServer(st)
		if err := mcpServer.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("MCP stdio server encountered error", "error", err)
			os.Exit(1)
		}
		return
	}

	if *channelsFlag || *leaveChannelFlag != 0 {
		sessionPath := tg.FindSession(configDir)
		if sessionPath == "" {
			slog.Error("no telegram session found in config directory", "dir", configDir)
			os.Exit(1)
		}
		storedID, _ := st.GetSetting(ctx, "tg_api_id")
		storedHash, _ := st.GetSetting(ctx, "tg_api_hash")
		appID, appHash := tg.Credentials(storedID, storedHash)

		client := tg.Client{
			AppID:       appID,
			AppHash:     appHash,
			SessionPath: sessionPath,
		}

		if *leaveChannelFlag != 0 {
			dialogs, err := client.FetchDialogs(ctx)
			if err != nil {
				slog.Error("failed to fetch dialogs to locate target channel", "error", err)
				os.Exit(1)
			}
			var target *tg.DialogInfo
			for _, d := range dialogs {
				if d.ID == *leaveChannelFlag {
					target = &d
					break
				}
			}
			if target == nil {
				slog.Error("channel ID not found among active dialogs", "id", *leaveChannelFlag)
				os.Exit(1)
			}
			if err := client.LeaveChannel(ctx, target.ID, target.AccessHash); err != nil {
				slog.Error("failed to leave channel", "id", target.ID, "title", target.Title, "error", err)
				os.Exit(1)
			}
			fmt.Printf("Successfully left: %s (ID: %d)\n", target.Title, target.ID)
			return
		}

		dialogs, err := client.FetchDialogs(ctx)
		if err != nil {
			slog.Error("failed to fetch telegram dialogs", "error", err)
			os.Exit(1)
		}

		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(dialogs)
		return
	}

	sched := cron.New(st, cron.Config{
		ConfigDir: configDir,
	})

	if *reprocessSinceFlag != "" {
		slog.Info("running raw ads reprocessing")
		since, err := time.Parse(time.RFC3339, *reprocessSinceFlag)
		if err != nil {
			slog.Error("invalid reprocess-since timestamp, must be RFC3339", "error", err)
			os.Exit(1)
		}
		until := time.Now().UTC()
		if *reprocessUntilFlag != "" {
			u, err := time.Parse(time.RFC3339, *reprocessUntilFlag)
			if err != nil {
				slog.Error("invalid reprocess-until timestamp, must be RFC3339", "error", err)
				os.Exit(1)
			}
			until = u
		}
		engTG := tg.NewEngine(st, configDir)
		savedTG, err := engTG.ReprocessBetween(ctx, since, until)
		if err != nil {
			slog.Error("tg reprocess failed", "error", err)
			os.Exit(1)
		}
		engHH := hh.NewEngine(st)
		savedHH, err := engHH.ReprocessBetween(ctx, since, until)
		if err != nil {
			slog.Error("hh reprocess failed", "error", err)
			os.Exit(1)
		}
		slog.Info("reprocessing completed", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
		return
	}

	if *digestFlag {
		slog.Info("running one-off digest pipeline")
		var since *time.Time
		if *digestSinceFlag != "" {
			t, err := time.Parse(time.RFC3339, *digestSinceFlag)
			if err != nil {
				slog.Error("invalid digest-since timestamp, must be RFC3339", "error", err)
				os.Exit(1)
			}
			since = &t
		}
		var until *time.Time
		if *digestUntilFlag != "" {
			t, err := time.Parse(time.RFC3339, *digestUntilFlag)
			if err != nil {
				slog.Error("invalid digest-until timestamp, must be RFC3339", "error", err)
				os.Exit(1)
			}
			until = &t
		}
		count, err := digest.BuildAndDeliverBetween(ctx, st, since, until, "")
		if err != nil {
			slog.Error("digest pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("digest pipeline completed", "included_jobs", count)
		return
	}

	if *tgFlag || *filterFlag {
		slog.Info("running one-off Telegram pipeline")
		if err := sched.Dispatcher().Run(ctx, cron.TaskTelegram); err != nil {
			slog.Error("telegram pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("telegram pipeline completed")
		return
	}

	if *hhFlag {
		slog.Info("running one-off HeadHunter pipeline")
		if err := sched.Dispatcher().Run(ctx, cron.TaskHeadHunter); err != nil {
			slog.Error("headhunter pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("headhunter pipeline completed")
		return
	}

	if *rankFlag {
		slog.Info("rank flag is deprecated; ranking is now performed during tg/hh ingestion")
		return
	}

	// Daemon mode: WebUI and Background Scheduler
	go sched.Start(ctx)
	defer sched.Stop()

	webServer := server.New(st, server.Config{
		ConfigDir:  configDir,
		Dispatcher: sched.Dispatcher(),
	})

	serverAddr := fmt.Sprintf("%s:%s", host, port)
	httpServer := &http.Server{
		Addr:              serverAddr,
		Handler:           webServer,
		ReadHeaderTimeout: 60 * time.Second,
		WriteTimeout:      30 * time.Minute,
		IdleTimeout:       15 * time.Minute,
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

	st, err := db.OpenReadOnly(ctx, dbPath)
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
