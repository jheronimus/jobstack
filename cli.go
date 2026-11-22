package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

const version = "1.0.0 (go-rewrite)"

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

func defaultPaths() (dataDir, configDir, host, port string) {
	defaultDataDir := "/var/lib/jobstack"
	defaultConfigDir := "/etc/jobstack"
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" && os.Geteuid() != 0 {
		if _, err := os.Stat("/var/lib/jobstack"); err != nil {
			defaultDataDir = filepath.Join(homeDir, ".local", "share", "jobstack")
			defaultConfigDir = filepath.Join(homeDir, ".config", "jobstack")
		}
	}
	dataDir = cmp.Or(os.Getenv("JOBSTACK_DATA_DIR"), defaultDataDir)
	configDir = cmp.Or(os.Getenv("JOBSTACK_CONFIG_DIR"), defaultConfigDir)
	port = cmp.Or(os.Getenv("JOBSTACK_PORT"), "8000")
	host = cmp.Or(os.Getenv("JOBSTACK_HOST"), "0.0.0.0")
	return
}

func openStore(ctx context.Context, dataDir string, readOnly bool) (*Store, func(), error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("create data dir %s: %w", dataDir, err)
	}
	dbPath := filepath.Join(dataDir, "jobstack.db")
	var st *Store
	var err error
	if readOnly {
		st, err = OpenReadOnly(ctx, dbPath)
	} else {
		st, err = Open(ctx, dbPath)
		if err == nil {
			if initErr := st.InitSchema(ctx); initErr != nil {
				_ = st.Close()
				return nil, nil, fmt.Errorf("init schema: %w", initErr)
			}
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("open database %s: %w", dbPath, err)
	}
	cleanup := func() {
		unloadCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		UnloadModels(unloadCtx, st)
		_ = st.Close()
	}
	return st, cleanup, nil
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

func buildRootCmd() *cobra.Command {
	defData, defConfig, defHost, defPort := defaultPaths()
	var (
		dataDir   string
		configDir string
		host      string
		port      string
	)

	rootCmd := &cobra.Command{
		Use:          "jobstack",
		Short:        "jobstack daemon and job search CLI",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunDaemon(cmd.Context(), dataDir, configDir, host, port)
		},
	}

	rootCmd.PersistentFlags().StringVar(&dataDir, "data-dir", defData, "Path to data directory")
	rootCmd.PersistentFlags().StringVar(&configDir, "config-dir", defConfig, "Path to config directory")
	rootCmd.PersistentFlags().StringVar(&host, "host", defHost, "Daemon HTTP bind host")
	rootCmd.PersistentFlags().StringVar(&port, "port", defPort, "Daemon HTTP bind port")

	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Start the background daemon process",
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunDaemon(cmd.Context(), dataDir, configDir, host, port)
		},
	}
	rootCmd.AddCommand(daemonCmd)

	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Print daemon version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("jobstack version %s\n", version)
		},
	}
	rootCmd.AddCommand(versionCmd)

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Print database statistics and daemon status",
		Run: func(cmd *cobra.Command, args []string) {
			printStatus(dataDir)
		},
	}
	rootCmd.AddCommand(statusCmd)

	getCmd := &cobra.Command{
		Use:   "get",
		Short: "Retrieve jobs, digests, channels, or status",
	}

	getJobsCmd := &cobra.Command{
		Use:   "jobs [ids...]",
		Short: "Get eligible jobs from the last 7 days, or specific jobs by ID",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, cleanup, err := openStore(cmd.Context(), dataDir, true)
			if err != nil {
				return err
			}
			defer cleanup()

			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")

			if len(args) > 0 {
				var results []*Job
				for _, id := range args {
					id = strings.TrimSpace(id)
					j, err := st.GetJobByAdsID(cmd.Context(), id)
					if err != nil {
						return fmt.Errorf("fetch job %s: %w", id, err)
					}
					if j != nil {
						results = append(results, j)
					}
				}
				if len(results) == 1 {
					return enc.Encode(results[0])
				}
				return enc.Encode(results)
			}

			since := time.Now().UTC().AddDate(0, 0, -7)
			jobs, err := st.GetJobsSince(cmd.Context(), &since, 1000)
			if err != nil {
				return fmt.Errorf("fetch jobs: %w", err)
			}
			var eligible []Job
			for _, j := range jobs {
				if j.IsEligible {
					eligible = append(eligible, j)
				}
			}
			return enc.Encode(eligible)
		},
	}

	getDigestCmd := &cobra.Command{
		Use:   "digest",
		Short: "Get the latest delivered digest as JSON",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, cleanup, err := openStore(cmd.Context(), dataDir, true)
			if err != nil {
				return err
			}
			defer cleanup()

			d, err := st.GetLastDigest(cmd.Context())
			if err != nil {
				return fmt.Errorf("fetch last digest: %w", err)
			}
			if d == nil {
				fmt.Println("null")
				return nil
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(d)
		},
	}

	getChannelsCmd := &cobra.Command{
		Use:   "channels",
		Short: "List subscribed Telegram channels and their state",
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionPath := FindSession(configDir)
			if sessionPath == "" {
				return fmt.Errorf("no telegram session found in %s", configDir)
			}
			st, cleanup, err := openStore(cmd.Context(), dataDir, true)
			if err != nil {
				return err
			}
			defer cleanup()

			storedID, _ := st.GetSetting(cmd.Context(), "tg_api_id")
			storedHash, _ := st.GetSetting(cmd.Context(), "tg_api_hash")
			appID, appHash := Credentials(storedID, storedHash)

			client := TGClient{
				AppID:       appID,
				AppHash:     appHash,
				SessionPath: sessionPath,
			}
			dialogs, err := client.FetchDialogs(cmd.Context())
			if err != nil {
				return fmt.Errorf("fetch telegram dialogs: %w", err)
			}
			for _, d := range dialogs {
				user := ""
				if d.Username != "" {
					user = fmt.Sprintf(" (@%s)", d.Username)
				}
				fmt.Printf("[%d] %s%s\n", d.ID, d.Title, user)
			}
			return nil
		},
	}

	getStatusCmd := &cobra.Command{
		Use:   "status",
		Short: "Print database statistics and daemon status",
		Run: func(cmd *cobra.Command, args []string) {
			printStatus(dataDir)
		},
	}

	getCmd.AddCommand(getJobsCmd, getDigestCmd, getChannelsCmd, getStatusCmd)
	rootCmd.AddCommand(getCmd)

	fixCmd := &cobra.Command{
		Use:   "fix <next-digest | last-digest | n>",
		Short: "Reprocess raw ads and update digest queues",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]
			st, cleanup, err := openStore(cmd.Context(), dataDir, false)
			if err != nil {
				return err
			}
			defer cleanup()

			ctx := cmd.Context()
			switch target {
			case "next-digest":
				slog.Info("reprocessing upcoming digest")
				since, err := st.GetUpcomingDigestSince(ctx)
				if err != nil {
					return fmt.Errorf("get upcoming digest cutoff: %w", err)
				}
				until := time.Now().UTC()
				slog.Info("resetting raw ads for upcoming digest", "since", since.Format(time.RFC3339), "until", until.Format(time.RFC3339))
				if err := st.ResetRawAdsBetween(ctx, since, until, ""); err != nil {
					return fmt.Errorf("reset raw ads: %w", err)
				}
				engTG := &TGEngine{st: st, configDir: configDir, SkipFetch: false}
				savedTG, err := engTG.Run(ctx, 50, nil)
				if err != nil {
					return fmt.Errorf("tg upcoming reprocess: %w", err)
				}
				engHH := &HHEngine{st: st, SkipFetch: false}
				savedHH, err := engHH.Run(ctx)
				if err != nil {
					return fmt.Errorf("hh upcoming reprocess: %w", err)
				}
				slog.Info("upcoming digest reprocessing completed", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
				return nil

			case "last-digest":
				slog.Info("reprocessing last delivered digest")
				since, until, err := st.GetLastDigestInterval(ctx)
				if err != nil {
					return fmt.Errorf("get last digest interval: %w", err)
				}
				slog.Info("resetting raw ads for last digest interval", "since", since.Format(time.RFC3339), "until", until.Format(time.RFC3339))
				if err := st.ResetRawAdsBetween(ctx, since, until, ""); err != nil {
					return fmt.Errorf("reset raw ads: %w", err)
				}
				engTG := &TGEngine{st: st, configDir: configDir, SkipFetch: true}
				savedTG, err := engTG.Run(ctx, 0, nil)
				if err != nil {
					return fmt.Errorf("tg last digest reprocess: %w", err)
				}
				engHH := &HHEngine{st: st, SkipFetch: true}
				savedHH, err := engHH.Run(ctx)
				if err != nil {
					return fmt.Errorf("hh last digest reprocess: %w", err)
				}
				slog.Info("re-evaluating and re-delivering last digest", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
				botURL, _ := st.GetSetting(ctx, "telegram_bot_base_url")
				count, err := BuildAndDeliverBetween(ctx, st, &since, &until, nil, botURL)
				if err != nil {
					return fmt.Errorf("redelivery of last digest: %w", err)
				}
				slog.Info("last digest re-delivery completed", "jobs_delivered", count)
				return nil

			default:
				n, err := strconv.Atoi(target)
				if err != nil || n <= 0 {
					return fmt.Errorf("invalid fix target %q (must be 'next-digest', 'last-digest', or a positive integer)", target)
				}
				slog.Info("reprocessing recent raw ads", "count", n)
				if err := st.ResetLastNRawAds(ctx, n); err != nil {
					return fmt.Errorf("reset last %d ads: %w", n, err)
				}
				engTG := &TGEngine{st: st, configDir: configDir, SkipFetch: true}
				savedTG, err := engTG.Run(ctx, 0, nil)
				if err != nil {
					return fmt.Errorf("tg reprocess: %w", err)
				}
				engHH := &HHEngine{st: st, SkipFetch: true}
				savedHH, err := engHH.Run(ctx)
				if err != nil {
					return fmt.Errorf("hh reprocess: %w", err)
				}
				slog.Info("reprocessing completed", "saved_tg_jobs", savedTG, "saved_hh_jobs", savedHH)
				return nil
			}
		},
	}
	rootCmd.AddCommand(fixCmd)

	addCmd := &cobra.Command{
		Use:   "add <channel>",
		Short: "Join a Telegram channel (by invite link or @username) and mute it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionPath := FindSession(configDir)
			if sessionPath == "" {
				return fmt.Errorf("no telegram session found in %s", configDir)
			}
			st, cleanup, err := openStore(cmd.Context(), dataDir, false)
			if err != nil {
				return err
			}
			defer cleanup()

			storedID, _ := st.GetSetting(cmd.Context(), "tg_api_id")
			storedHash, _ := st.GetSetting(cmd.Context(), "tg_api_hash")
			appID, appHash := Credentials(storedID, storedHash)

			client := TGClient{
				AppID:       appID,
				AppHash:     appHash,
				SessionPath: sessionPath,
			}

			target := args[0]
			var title string
			if IsInviteTarget(target) {
				title, err = client.JoinInvite(cmd.Context(), target)
			} else {
				title, err = client.JoinUsername(cmd.Context(), target)
			}
			if err != nil {
				return fmt.Errorf("failed to join %s: %w", target, err)
			}
			fmt.Printf("Successfully joined: %s\n", title)

			dialogs, err := client.FetchDialogs(cmd.Context())
			if err != nil {
				slog.Warn("could not fetch dialogs to mute channel", "error", err)
				return nil
			}
			cleanTarget := strings.TrimPrefix(target, "@")
			var d *DialogInfo
			for _, item := range dialogs {
				if item.Title == title || strings.EqualFold(item.Username, cleanTarget) {
					d = &item
					break
				}
			}
			if d != nil {
				if err := client.MuteChannel(cmd.Context(), d.ID, d.AccessHash); err != nil {
					slog.Warn("failed to mute channel", "id", d.ID, "error", err)
				} else {
					fmt.Printf("Successfully muted: %s (ID: %d)\n", d.Title, d.ID)
				}
			}
			return nil
		},
	}
	rootCmd.AddCommand(addCmd)

	leaveCmd := &cobra.Command{
		Use:   "leave <channel>",
		Short: "Leave a Telegram channel (by ID or @username)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sessionPath := FindSession(configDir)
			if sessionPath == "" {
				return fmt.Errorf("no telegram session found in %s", configDir)
			}
			st, cleanup, err := openStore(cmd.Context(), dataDir, false)
			if err != nil {
				return err
			}
			defer cleanup()

			storedID, _ := st.GetSetting(cmd.Context(), "tg_api_id")
			storedHash, _ := st.GetSetting(cmd.Context(), "tg_api_hash")
			appID, appHash := Credentials(storedID, storedHash)

			client := TGClient{
				AppID:       appID,
				AppHash:     appHash,
				SessionPath: sessionPath,
			}

			target := args[0]
			dialogs, err := client.FetchDialogs(cmd.Context())
			if err != nil {
				return fmt.Errorf("fetch dialogs: %w", err)
			}
			cleanTarget := strings.TrimPrefix(target, "@")
			var d *DialogInfo
			for _, item := range dialogs {
				if strconv.FormatInt(item.ID, 10) == target || strings.EqualFold(item.Username, cleanTarget) {
					d = &item
					break
				}
			}
			if d == nil {
				return fmt.Errorf("channel %q not found among active dialogs", target)
			}
			if err := client.LeaveChannel(cmd.Context(), d.ID, d.AccessHash); err != nil {
				return fmt.Errorf("failed to leave channel: %w", err)
			}
			_ = st.DeleteChannelState(cmd.Context(), d.ID)
			fmt.Printf("Successfully left: %s (ID: %d)\n", d.Title, d.ID)
			return nil
		},
	}
	rootCmd.AddCommand(leaveCmd)

	return rootCmd
}

func runCLI() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cmd := buildRootCmd()
	if err := cmd.ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}
