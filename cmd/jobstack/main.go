package main

import (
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
	"strconv"
	"strings"
	"syscall"
	"time"

	"jobstack/internal/classifier"
	"jobstack/internal/digest"
	"jobstack/internal/fetch/headhunter"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/normalizer"
	"jobstack/internal/orchestrator"
	"jobstack/internal/server"
	"jobstack/internal/store"
	tgbot "jobstack/internal/telegram"
)

func main() {
	fetchTG := flag.Bool("fetch-telegram", false, "Trigger one-off Telegram channels fetch job")
	fetchHH := flag.Bool("fetch-hh", false, "Trigger one-off HeadHunter search fetch job")
	normFlag := flag.Bool("normalize", false, "Trigger one-off normalization job on pending raw ads")
	classifyFlag := flag.Bool("classify", false, "Trigger one-off classification scoring on normalized jobs")
	digestFlag := flag.Bool("digest", false, "Trigger one-off daily digest generation and Telegram delivery")
	hhRaiseFlag := flag.Bool("hh-raise", false, "Trigger one-off HeadHunter resume auto-raise")
	hhRefreshFlag := flag.Bool("hh-refresh", false, "Trigger one-off HeadHunter activity refresh")
	statusFlag := flag.Bool("status", false, "Print database stats and exit")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	dataDir := getEnv("JOBSTACK_DATA_DIR", "/var/lib/jobstack")
	configDir := getEnv("JOBSTACK_CONFIG_DIR", "/etc/jobstack")
	port := getEnv("JOBSTACK_PORT", "8000")
	host := getEnv("JOBSTACK_HOST", "0.0.0.0")

	if *statusFlag {
		dbPath := filepath.Join(dataDir, "jobstack.db")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		st, err := store.Open(ctx, dbPath)
		if err != nil {
			fmt.Printf("Jobstack daemon status: error opening store (%v)\n", err)
			return
		}
		defer func() { _ = st.Close() }()

		settings, err := st.GetAllSettings(ctx)
		if err != nil {
			fmt.Printf("Jobstack daemon status: ok (version: go-rewrite, store error: %v)\n", err)
			return
		}
		jobsCount, _ := st.CountJobs(ctx)
		pending, _ := st.GetPendingRawAds(ctx, 5000)
		fmt.Printf("Jobstack daemon status: ok (version: go-rewrite, configured settings: %d, pending ads: %d, normalized jobs: %d)\n",
			len(settings), len(pending), jobsCount)
		return
	}

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		slog.Error("failed to create data dir", "path", dataDir, "error", err)
		os.Exit(1)
	}

	dbPath := filepath.Join(dataDir, "jobstack.db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	slog.Info("opening database store", "path", dbPath)
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		slog.Error("failed to open database store", "error", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	// Handle one-off CLI flags
	if *fetchTG {
		runTelegramFetch(ctx, st, configDir)
		return
	}

	if *fetchHH {
		runHeadhunterFetch(ctx, st)
		return
	}

	if *normFlag {
		runNormalization(ctx, st)
		return
	}

	if *classifyFlag {
		runClassification(ctx, st)
		return
	}

	if *digestFlag {
		runDigestPipeline(ctx, st)
		return
	}

	if *hhRaiseFlag {
		runHeadhunterRaise(ctx, st)
		return
	}

	if *hhRefreshFlag {
		runHeadhunterRefresh(ctx, st)
		return
	}

	// Default daemon mode: WebUI and Background Scheduler
	orch := orchestrator.New(st, orchestrator.Config{
		ConfigDir: configDir,
	})
	go orch.Start(ctx)
	defer orch.Stop()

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

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigChan
	slog.Info("shutdown signal received", "signal", sig.String())

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}

	slog.Info("jobstack daemon stopped cleanly")
}

func printStatus(ctx context.Context, st *store.Store) {
	pending, err := st.GetPendingRawAds(ctx, 1000)
	if err != nil {
		slog.Error("failed to query pending ads", "error", err)
		return
	}
	providers, _ := st.GetActiveProviders(ctx)
	jobsCount, _ := st.CountJobs(ctx)
	fmt.Printf("Jobstack Status:\n- Pending raw ads: %d\n- Normalized jobs: %d\n- Active AI providers: %d\n",
		len(pending), jobsCount, len(providers))
}

func runTelegramFetch(ctx context.Context, st *store.Store, configDir string) {
	slog.Info("starting Telegram fetch job")

	sessionPath := findSessionFile(configDir)
	if sessionPath == "" {
		slog.Error("no telegram .session file found in config dir", "config_dir", configDir)
		os.Exit(1)
	}
	slog.Info("found telegram session file", "path", sessionPath)

	appID, _ := strconv.Atoi(getEnv("TG_API_ID", "0"))
	appHash := getEnv("TG_API_HASH", "")

	if appID == 0 || appHash == "" {
		if val, _ := st.GetSetting(ctx, "tg_api_id"); val != "" {
			appID, _ = strconv.Atoi(val)
		}
		if val, _ := st.GetSetting(ctx, "tg_api_hash"); val != "" {
			appHash = val
		}
	}

	if appID == 0 || appHash == "" {
		slog.Error("TG_API_ID and TG_API_HASH must be configured via env or settings table")
		os.Exit(1)
	}

	cfg := tgfetch.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	fetcher := tgfetch.NewFetcher(cfg)

	fetchCtx, fetchCancel := context.WithTimeout(ctx, 60*time.Second)
	defer fetchCancel()

	totalSaved, err := fetcher.FetchAllFolders(fetchCtx, st, 50)
	if err != nil {
		slog.Warn("fetch all folders finished with notice", "error", err)
	}

	channelsRaw, _ := st.GetSetting(ctx, "telegram_channels")
	var channels []tgfetch.ChannelTarget
	if channelsRaw != "" {
		_ = json.Unmarshal([]byte(channelsRaw), &channels)
	}

	for _, ch := range channels {
		slog.Info("fetching configured channel", "username", ch.Username, "id", ch.ID, "category", ch.Category)
		saved, err := fetcher.FetchAndStoreChannel(ctx, st, ch, 50)
		if err != nil {
			slog.Error("failed to fetch channel", "channel", ch.Username, "error", err)
			continue
		}
		slog.Info("fetched channel", "channel", ch.Username, "new_ads", saved)
		totalSaved += saved
	}

	slog.Info("Telegram fetch job completed", "total_new_ads", totalSaved)
}

func runHeadhunterFetch(ctx context.Context, st *store.Store) {
	slog.Info("starting HeadHunter fetch job")

	queriesRaw, _ := st.GetSetting(ctx, "hh_queries")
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

	fetcher := headhunter.NewFetcher(headhunter.Config{})

	fetchCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	totalSaved, err := fetcher.FetchAllQueries(fetchCtx, st, queries, 20)
	if err != nil {
		slog.Error("HeadHunter fetch failed", "error", err)
		return
	}

	slog.Info("HeadHunter fetch job completed", "total_new_vacancies", totalSaved)
}

func runNormalization(ctx context.Context, st *store.Store) {
	slog.Info("starting Normalization job on pending raw ads")
	norm := normalizer.New(st)
	normCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	processed, saved, err := norm.ProcessPendingAds(normCtx, 50)
	if err != nil {
		slog.Error("normalization job failed", "error", err)
		return
	}

	slog.Info("normalization job completed", "ads_processed", processed, "jobs_created", saved)
}

func runClassification(ctx context.Context, st *store.Store) {
	slog.Info("starting Classification job on normalized jobs")
	jobs, err := st.GetJobs(ctx, 50)
	if err != nil {
		slog.Error("failed to query jobs", "error", err)
		return
	}
	if len(jobs) == 0 {
		slog.Info("no normalized jobs to classify")
		return
	}

	cls := classifier.New(st)
	classCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	scoredJobs, err := cls.ClassifyJobs(classCtx, jobs)
	if err != nil {
		slog.Error("classification failed", "error", err)
		return
	}

	slog.Info("classification completed", "total_matched_jobs", len(scoredJobs))
	for _, sj := range scoredJobs {
		fmt.Printf("[%s | Score: %d] %s @ %s (%s) - %s\n  Why: %s\n",
			sj.Tier, sj.Score, sj.Job.Title, sj.Job.Employer, sj.Job.WorkMode, sj.Job.Salary, sj.FitReason)
	}
}

func runDigestPipeline(ctx context.Context, st *store.Store) {
	slog.Info("starting Daily Digest generation and delivery pipeline")

	// 1. Normalize pending ads
	norm := normalizer.New(st)
	proc, created, _ := norm.ProcessPendingAds(ctx, 100)
	slog.Info("normalization phase complete", "ads_processed", proc, "jobs_created", created)

	// 2. Query normalized jobs
	jobs, err := st.GetJobs(ctx, 50)
	if err != nil || len(jobs) == 0 {
		slog.Info("no normalized jobs available for digest")
		return
	}

	// 3. Classify jobs
	cls := classifier.New(st)
	classCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	scoredJobs, err := cls.ClassifyJobs(classCtx, jobs)
	if err != nil {
		slog.Error("classification failed", "error", err)
		return
	}
	slog.Info("classification phase complete", "matching_vacancies", len(scoredJobs))

	// 4. Format digest
	tmpl, _ := st.GetSetting(ctx, "digest_template")
	digestText := digest.Format(scoredJobs, tmpl)

	// 5. Deliver via Telegram bot
	token, _ := st.GetSetting(ctx, "telegram_token")
	if token == "" {
		token = getEnv("TELEGRAM_BOT_TOKEN", "")
	}
	chatIDStr, _ := st.GetSetting(ctx, "telegram_chat_id")
	if chatIDStr == "" {
		chatIDStr = getEnv("TELEGRAM_RECIPIENT", "")
	}
	chatID, _ := strconv.ParseInt(chatIDStr, 10, 64)

	if token == "" || chatID == 0 {
		slog.Error("cannot deliver digest: missing token or chat_id", "token_configured", token != "", "chat_id", chatID)
		fmt.Printf("\n--- Formatted Digest (Preview) ---\n%s\n", digestText)
		return
	}

	bot := tgbot.NewBot(tgbot.BotConfig{
		Token: token,
	})

	if err := bot.DeliverDigest(ctx, st, chatID, digestText); err != nil {
		slog.Error("failed to deliver digest", "error", err)
		return
	}

	slog.Info("Daily digest delivered and recorded successfully!")
}

func runHeadhunterRaise(ctx context.Context, st *store.Store) {
	slog.Info("starting HeadHunter resume raise job")
	cookies, _ := st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		slog.Error("no hh_cookies configured in settings")
		os.Exit(1)
	}

	session := headhunter.NewHumanSession(headhunter.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RaiseResumes(ctx)
	if err != nil {
		slog.Error("HeadHunter raise failed", "error", err)
		os.Exit(1)
	}

	fmt.Printf("HeadHunter Raise Result: %s (Discovered: %d, Actionable: %d, Raised: %d)\n",
		res.Message, res.Discovered, res.Actionable, res.Raised)
}

func runHeadhunterRefresh(ctx context.Context, st *store.Store) {
	slog.Info("starting HeadHunter activity refresh job")
	cookies, _ := st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		slog.Error("no hh_cookies configured in settings")
		os.Exit(1)
	}

	targetPercentStr, _ := st.GetSetting(ctx, "hh_refresh_target_percent")
	targetPercent, _ := strconv.Atoi(targetPercentStr)
	if targetPercent <= 0 {
		targetPercent = 100
	}

	queriesRaw, _ := st.GetSetting(ctx, "hh_queries")
	var queries []string
	if queriesRaw != "" {
		_ = json.Unmarshal([]byte(queriesRaw), &queries)
	}

	session := headhunter.NewHumanSession(headhunter.SessionConfig{
		Cookies: cookies,
	})

	res, err := session.RefreshActivity(ctx, st, targetPercent, 10, queries)
	if err != nil {
		slog.Error("HeadHunter refresh failed", "error", err)
		os.Exit(1)
	}

	fmt.Printf("HeadHunter Refresh Result: %s (Initial: %d%%, Final: %d%%, Pages Visited: %d)\n",
		res.Message, res.InitialPercent, res.FinalPercent, res.PagesVisited)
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
	// Check directory glob
	matches, _ := filepath.Glob(filepath.Join(configDir, "*.session"))
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
