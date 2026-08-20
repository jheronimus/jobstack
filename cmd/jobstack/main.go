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
	"syscall"
	"time"

	"jobstack/internal/fetch/telegram"
	"jobstack/internal/store"
)

func main() {
	fetchTG := flag.Bool("fetch-telegram", false, "Trigger one-off Telegram channels fetch job")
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
			os.Exit(1)
		}
		defer func() { _ = st.Close() }()

		settings, err := st.GetAllSettings(ctx)
		if err != nil {
			fmt.Printf("Jobstack daemon status: ok (version: go-rewrite, store error: %v)\n", err)
			return
		}
		fmt.Printf("Jobstack daemon status: ok (version: go-rewrite, configured settings: %d)\n", len(settings))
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
	if *statusFlag {
		printStatus(ctx, st)
		return
	}

	if *fetchTG {
		runTelegramFetch(ctx, st, configDir)
		return
	}

	// Default daemon mode: HTTP server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","version":"go-rewrite"}`))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		pending, err := st.GetPendingRawAds(r.Context(), 1000)
		pendingCount := len(pending)
		if err != nil {
			pendingCount = -1
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"status":"ok","pending_ads":%d}`, pendingCount)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("jobstack daemon is running\n"))
	})

	serverAddr := fmt.Sprintf("%s:%s", host, port)
	srv := &http.Server{
		Addr:         serverAddr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		slog.Info("starting HTTP server", "addr", serverAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

	if err := srv.Shutdown(shutdownCtx); err != nil {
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
	fmt.Printf("Jobstack Status:\n- Pending raw ads: %d\n- Active AI providers: %d\n", len(pending), len(providers))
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

	cfg := telegram.ClientConfig{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	fetcher := telegram.NewFetcher(cfg)

	fetchCtx, fetchCancel := context.WithTimeout(ctx, 60*time.Second)
	defer fetchCancel()

	totalSaved, err := fetcher.FetchAllFolders(fetchCtx, st, 50)
	if err != nil {
		slog.Warn("fetch all folders finished with notice", "error", err)
	}

	channelsRaw, _ := st.GetSetting(ctx, "telegram_channels")
	var channels []telegram.ChannelTarget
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
