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
	"strconv"
	"strings"
	"syscall"
	"time"
)

const version = "1.0.0 (go-rewrite)"

type jobsFlagValue struct {
	set   bool
	limit int
}

func (f *jobsFlagValue) String() string {
	return strconv.Itoa(f.limit)
}

func (f *jobsFlagValue) Set(s string) error {
	f.set = true
	if s == "" || s == "true" {
		f.limit = 50
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	if n <= 0 {
		n = 50
	}
	f.limit = n
	return nil
}

func (f *jobsFlagValue) IsBoolFlag() bool {
	return true
}

// ResolveChannelIDs converts a comma-separated list of Telegram channel IDs
// and @usernames into channel IDs, resolving usernames against channel_state.
func ResolveChannelIDs(ctx context.Context, st *Store, spec string) ([]int64, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var ids []int64
	for _, token := range strings.Split(spec, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if id, err := strconv.ParseInt(token, 10, 64); err == nil {
			ids = append(ids, id)
			continue
		}
		username := strings.TrimPrefix(token, "@")
		id, err := st.GetChannelIDByUsername(ctx, username)
		if err != nil {
			return nil, fmt.Errorf("lookup channel %q: %w", token, err)
		}
		if id == 0 {
			return nil, fmt.Errorf("channel %q is not present in channel_state", token)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// JobCLIItem represents a job ad serialized for CLI and AI agent consumers.
type JobCLIItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Company     string `json:"company"`
	Location    string `json:"location,omitempty"`
	WorkMode    string `json:"work_mode,omitempty"`
	Salary      string `json:"salary,omitempty"`
	URL         string `json:"url"`
	SourceTGURL string `json:"source_tg_url,omitempty"`
	FitReason   string `json:"fit_reason,omitempty"`
	Description string `json:"description"`
}

// DigestCLIItem represents a digest entry serialized for CLI and AI agent consumers.
type DigestCLIItem struct {
	ID        int64     `json:"id"`
	Text      string    `json:"text"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func main() {
	statusFlag := flag.Bool("status", false, "Print database stats and exit")
	digestFlag := flag.Bool("digest", false, "Trigger one-off digest pipeline execution and exit")
	digestSinceFlag := flag.String("digest-since", "", "Lower cutoff timestamp (RFC3339) for digest vacancies (e.g. 2026-10-14T11:00:00+03:00)")
	digestUntilFlag := flag.String("digest-until", "", "Upper cutoff timestamp (RFC3339) for digest vacancies (e.g. 2026-10-15T11:00:00+03:00)")
	digestChannelsFlag := flag.String("digest-channels", "", "Comma-separated Telegram channel IDs or @usernames to restrict the one-off digest to")
	reprocessSinceFlag := flag.String("reprocess-since", "", "Reprocess raw ads published after timestamp (RFC3339)")
	reprocessUntilFlag := flag.String("reprocess-until", "", "Reprocess raw ads published before timestamp (RFC3339)")
	reprocessPendingFlag := flag.Bool("reprocess-pending", false, "Reprocess all raw ads that currently have processed_at IS NULL")
	reEvaluateSinceFlag := flag.String("re-evaluate-since", "", "Re-evaluate existing jobs evaluated after timestamp (RFC3339)")
	tgFlag := flag.Bool("tg", false, "Run Telegram ingestion, cleaning, and evaluation once and exit")
	tgChannelsFlag := flag.String("tg-channels", "", "Comma-separated Telegram channel IDs or @usernames to restrict the one-off ingestion to")
	hhFlag := flag.Bool("hh", false, "Run HeadHunter search, cleaning, and evaluation once and exit")

	var jobsFlag jobsFlagValue
	flag.Var(&jobsFlag, "jobs", "List recent eligible jobs as JSON and exit (optional limit: -jobs=50)")
	jobIDFlag := flag.String("job", "", "Show job details by ID as JSON and exit")
	lastDigestFlag := flag.Bool("last-digest", false, "Show last digest as JSON and exit")
	searchHHFlag := flag.String("search-hh", "", "Search HeadHunter live vacancies, print JSON results to stdout and exit")

	channelsFlag := flag.Bool("channels", false, "List all subscribed Telegram channels and groups and exit")
	leaveChannelFlag := flag.Int64("leave-channel", 0, "Leave a Telegram channel or group by ID and exit")
	muteChannelFlag := flag.Int64("mute-channel", 0, "Mute a Telegram channel or group by ID and exit")
	joinFlag := flag.String("join", "", "Join a Telegram channel or group by invite link (t.me/+...) or @username and exit")
	versionFlag := flag.Bool("version", false, "Print daemon version and exit")

	// Pre-scan os.Args for "-jobs <n>" pattern
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "-jobs" && i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
			if n, err := strconv.Atoi(os.Args[i+1]); err == nil && n > 0 {
				jobsFlag.set = true
				jobsFlag.limit = n
				os.Args = append(os.Args[:i+1], os.Args[i+2:]...)
				break
			}
		}
	}

	flag.Parse()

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

	isReadOnlyMode := jobsFlag.set || *jobIDFlag != "" || *lastDigestFlag || *searchHHFlag != ""
	var st *Store
	var err error
	if isReadOnlyMode {
		st, err = OpenReadOnly(ctx, dbPath)
	} else {
		st, err = Open(ctx, dbPath)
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

	if jobsFlag.set {
		limit := jobsFlag.limit
		if limit <= 0 {
			limit = 50
		}
		jobs, err := st.GetEligibleJobs(ctx, limit)
		if err != nil {
			slog.Error("failed to fetch eligible jobs", "error", err)
			os.Exit(1)
		}
		items := make([]JobCLIItem, 0, len(jobs))
		for _, j := range jobs {
			items = append(items, JobCLIItem{
				ID:          j.AdsID,
				Title:       j.Title,
				Company:     j.Employer,
				Location:    j.Location,
				WorkMode:    j.WorkMode,
				Salary:      j.Salary,
				URL:         j.PrimaryURL(),
				SourceTGURL: j.SecondaryTGURL(),
				FitReason:   j.FitReason,
				Description: j.Body,
			})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(items)
		return
	}

	if *jobIDFlag != "" {
		id := strings.TrimSpace(*jobIDFlag)
		job, err := st.GetJobByAdsID(ctx, id)
		if err != nil {
			slog.Error("failed to fetch job by ID", "id", id, "error", err)
			os.Exit(1)
		}
		if job == nil {
			fmt.Fprintf(os.Stderr, "job with id %q not found\n", id)
			os.Exit(1)
		}
		item := JobCLIItem{
			ID:          job.AdsID,
			Title:       job.Title,
			Company:     job.Employer,
			Location:    job.Location,
			WorkMode:    job.WorkMode,
			Salary:      job.Salary,
			URL:         job.PrimaryURL(),
			SourceTGURL: job.SecondaryTGURL(),
			FitReason:   job.FitReason,
			Description: job.Body,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(item)
		return
	}

	if *lastDigestFlag {
		d, err := st.GetLastDigest(ctx)
		if err != nil {
			slog.Error("failed to fetch last digest", "error", err)
			os.Exit(1)
		}
		if d == nil {
			fmt.Println("null")
			return
		}
		item := DigestCLIItem{
			ID:        d.ID,
			Text:      d.DigestText,
			Status:    d.Status,
			CreatedAt: d.CreatedAt,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(item)
		return
	}

	if *searchHHFlag != "" {
		cookies, _ := st.GetSetting(ctx, "hh_cookies")
		client := NewHHClient(cookies)
		jobs, err := client.Search(ctx, *searchHHFlag, 20)
		if err != nil {
			slog.Error("search failed", "error", err)
			os.Exit(1)
		}
		var items []JobCLIItem
		for _, j := range jobs {
			salStr := ""
			if j.SalaryMin > 0 && j.SalaryMax > 0 {
				salStr = fmt.Sprintf("%d – %d %s", j.SalaryMin, j.SalaryMax, j.SalaryCurrency)
			} else if j.SalaryMin > 0 {
				salStr = fmt.Sprintf("от %d %s", j.SalaryMin, j.SalaryCurrency)
			} else if j.SalaryMax > 0 {
				salStr = fmt.Sprintf("до %d %s", j.SalaryMax, j.SalaryCurrency)
			}
			items = append(items, JobCLIItem{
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

	if *channelsFlag || *leaveChannelFlag != 0 || *joinFlag != "" || *muteChannelFlag != 0 {
		sessionPath := FindSession(configDir)
		if sessionPath == "" {
			slog.Error("no telegram session found in config directory", "dir", configDir)
			os.Exit(1)
		}
		storedID, _ := st.GetSetting(ctx, "tg_api_id")
		storedHash, _ := st.GetSetting(ctx, "tg_api_hash")
		appID, appHash := Credentials(storedID, storedHash)

		client := TGClient{
			AppID:       appID,
			AppHash:     appHash,
			SessionPath: sessionPath,
		}

		if *joinFlag != "" {
			var title string
			var err error
			if IsInviteTarget(*joinFlag) {
				title, err = client.JoinInvite(ctx, *joinFlag)
			} else {
				title, err = client.JoinUsername(ctx, *joinFlag)
			}
			if err != nil {
				slog.Error("failed to join", "target", *joinFlag, "error", err)
				os.Exit(1)
			}
			fmt.Printf("Successfully joined: %s\n", title)
			return
		}

		if *muteChannelFlag != 0 {
			dialogs, err := client.FetchDialogs(ctx)
			if err != nil {
				slog.Error("failed to fetch dialogs to locate target channel", "error", err)
				os.Exit(1)
			}
			var target *DialogInfo
			for _, d := range dialogs {
				if d.ID == *muteChannelFlag {
					target = &d
					break
				}
			}
			if target == nil {
				slog.Error("channel ID not found among active dialogs", "id", *muteChannelFlag)
				os.Exit(1)
			}
			if err := client.MuteChannel(ctx, target.ID, target.AccessHash); err != nil {
				slog.Error("failed to mute channel", "id", target.ID, "title", target.Title, "error", err)
				os.Exit(1)
			}
			fmt.Printf("Successfully muted: %s (ID: %d)\n", target.Title, target.ID)
			return
		}

		if *leaveChannelFlag != 0 {
			dialogs, err := client.FetchDialogs(ctx)
			if err != nil {
				slog.Error("failed to fetch dialogs to locate target channel", "error", err)
				os.Exit(1)
			}
			var target *DialogInfo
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
			_ = st.DeleteChannelState(ctx, target.ID)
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

	sched := NewScheduler(st, CronConfig{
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
		engTG := NewTGEngine(st, configDir)
		savedTG, err := engTG.ReprocessBetween(ctx, since, until)
		if err != nil {
			slog.Error("tg reprocess failed", "error", err)
			os.Exit(1)
		}
		engHH := NewHHEngine(st)
		savedHH, err := engHH.ReprocessBetween(ctx, since, until)
		if err != nil {
			slog.Error("hh reprocess failed", "error", err)
			os.Exit(1)
		}
		slog.Info("reprocessing completed", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
		return
	}

	if *reprocessPendingFlag {
		slog.Info("running pending ads processing")
		engTG := NewTGEngine(st, configDir)
		savedTG, err := engTG.ReprocessPending(ctx)
		if err != nil {
			slog.Error("tg reprocess pending failed", "error", err)
			os.Exit(1)
		}
		engHH := NewHHEngine(st)
		savedHH, err := engHH.ReprocessPending(ctx)
		if err != nil {
			slog.Error("hh reprocess pending failed", "error", err)
			os.Exit(1)
		}
		slog.Info("pending processing completed", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
		return
	}

	if *reEvaluateSinceFlag != "" {
		slog.Info("running jobs re-evaluation")
		since, err := time.Parse(time.RFC3339, *reEvaluateSinceFlag)
		if err != nil {
			slog.Error("invalid re-evaluate-since timestamp, must be RFC3339", "error", err)
			os.Exit(1)
		}
		jobs, err := st.GetJobsEvaluatedSince(ctx, since)
		if err != nil {
			slog.Error("get jobs evaluated since failed", "error", err)
			os.Exit(1)
		}
		slog.Info("re-evaluating jobs", "count", len(jobs))
		updated := 0
		for idx, job := range jobs {
			eval, err := EvaluateJob(ctx, st, job)
			if err != nil {
				slog.Warn("evaluate job failed", "ads_id", job.AdsID, "error", err)
				continue
			}
			job.Country = eval.Country
			job.Town = eval.Town
			job.WorkMode = eval.WorkMode
			job.IsTargetRole = eval.IsTargetRole
			job.IsEngineering = eval.IsEngineering
			job.IsEntryLevel = eval.IsEntryLevel
			job.IsEligible = eval.IsEligible
			job.FitReason = eval.FitReason
			job.EvaluatedAt = &eval.EvaluatedAt
			if err := st.SaveJob(ctx, job); err != nil {
				slog.Warn("save re-evaluated job failed", "ads_id", job.AdsID, "error", err)
				continue
			}
			updated++
			slog.Info("job re-evaluated", "index", idx+1, "total", len(jobs), "ads_id", job.AdsID, "title", job.Title, "eligible", job.IsEligible, "fit_reason", job.FitReason)
		}
		slog.Info("jobs re-evaluation completed", "updated", updated)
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
		channelIDs, err := ResolveChannelIDs(ctx, st, *digestChannelsFlag)
		if err != nil {
			slog.Error("failed to resolve digest channels", "error", err)
			os.Exit(1)
		}
		count, err := BuildAndDeliverBetween(ctx, st, since, until, channelIDs, "")
		if err != nil {
			slog.Error("digest pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("digest pipeline completed", "included_jobs", count)
		return
	}

	if *tgFlag {
		slog.Info("running one-off Telegram pipeline")
		if tgChannelIDs, err := ResolveChannelIDs(ctx, st, *tgChannelsFlag); err != nil {
			slog.Error("failed to resolve telegram channels", "error", err)
			os.Exit(1)
		} else if len(tgChannelIDs) > 0 {
			slog.Info("ingesting only selected channels", "count", len(tgChannelIDs))
			engTG := NewTGEngine(st, configDir)
			taskCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
			defer cancel()
			if _, err := engTG.Run(taskCtx, 50, tgChannelIDs); err != nil {
				slog.Error("telegram pipeline failed", "error", err)
				os.Exit(1)
			}
		} else if err := sched.Dispatcher().Run(ctx, TaskTelegram); err != nil {
			slog.Error("telegram pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("telegram pipeline completed")
		return
	}

	if *hhFlag {
		slog.Info("running one-off HeadHunter pipeline")
		if err := sched.Dispatcher().Run(ctx, TaskHeadHunter); err != nil {
			slog.Error("headhunter pipeline failed", "error", err)
			os.Exit(1)
		}
		slog.Info("headhunter pipeline completed")
		return
	}

	// Daemon mode: WebUI and Background Scheduler
	go sched.Start(ctx)
	defer sched.Stop()

	webServer := NewServer(st, ServerConfig{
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

	st, err := OpenReadOnly(ctx, dbPath)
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
	unrankedCount, _ := st.CountUnevaluatedJobs(ctx)
	pendingCount, _ := st.CountPendingRawAds(ctx)
	fmt.Printf("Jobstack daemon status: ok (version: %s, configured settings: %d, pending ads: %d, normalized jobs: %d, unranked jobs: %d)\n",
		version, len(settings), pendingCount, jobsCount, unrankedCount)
}
