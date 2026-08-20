package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"jobstack/internal/store"
	_ "modernc.org/sqlite"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	pythonDBPath := flag.String("from-python-db", "", "Path to legacy Python jobstack.db")
	goDBPath := flag.String("to-go-db", "/var/lib/jobstack/jobstack.db", "Path to new Go jobstack.db")
	flag.Parse()

	if *pythonDBPath == "" {
		slog.Error("missing required flag: -from-python-db")
		flag.Usage()
		os.Exit(1)
	}

	ctx := context.Background()

	slog.Info("opening destination Go database", "path", *goDBPath)
	st, err := store.Open(ctx, *goDBPath)
	if err != nil {
		slog.Error("failed to open Go database", "error", err)
		os.Exit(1)
	}
	defer func() { _ = st.Close() }()

	slog.Info("opening source Python database in read-only mode", "path", *pythonDBPath)
	dsn := *pythonDBPath
	if !strings.Contains(dsn, "mode=ro") {
		if strings.Contains(dsn, "?") {
			dsn += "&mode=ro"
		} else {
			dsn += "?mode=ro"
		}
	}

	pyDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		slog.Error("failed to open Python database", "error", err)
		os.Exit(1)
	}
	defer func() { _ = pyDB.Close() }()

	if err := importSettings(ctx, pyDB, st); err != nil {
		slog.Error("failed to import settings", "error", err)
		os.Exit(1)
	}

	slog.Info("import completed successfully!")
}

func importSettings(ctx context.Context, pyDB *sql.DB, st *store.Store) error {
	// 1. Read global_settings from Python DB
	globalSettings := make(map[string]string)
	rows, err := pyDB.QueryContext(ctx, "SELECT key, value FROM global_settings;")
	if err == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err == nil {
				globalSettings[k] = v
			}
		}
	}

	// 2. Read primary user prefs & telegram_id
	var (
		telegramChatID int64
		targetRoles    string
		targetDomains  string
		minSalary      int
		workMode       string
		scoringRubric  string
		systemPrompt   string
		scheduleTime   string
	)

	userRow := pyDB.QueryRowContext(ctx, `
		SELECT u.telegram_id, COALESCE(p.target_roles, ''), COALESCE(p.target_domains, ''),
		       COALESCE(p.min_salary, 0), COALESCE(p.work_mode, 'any'),
		       COALESCE(p.prompt_rubric, ''), COALESCE(p.prompt_system, ''),
		       COALESCE(p.schedule, '09:00')
		FROM users u
		LEFT JOIN user_prefs p ON u.id = p.user_id
		LIMIT 1;
	`)
	_ = userRow.Scan(
		&telegramChatID,
		&targetRoles,
		&targetDomains,
		&minSalary,
		&workMode,
		&scoringRubric,
		&systemPrompt,
		&scheduleTime,
	)

	// 3. Populate AI Provider in Go DB
	endpoint := globalSettings["llm_base_url"]
	if endpoint == "" {
		endpoint = globalSettings["llm_endpoint"]
	}
	if endpoint == "" {
		endpoint = "https://api.openai.com/v1"
	}
	apiKey := globalSettings["llm_api_key"]
	model := globalSettings["llm_model"]
	if model == "" {
		model = "gpt-4o-mini"
	}

	if apiKey != "" {
		slog.Info("importing primary AI provider", "model", model, "endpoint", endpoint)
		err := st.SaveProvider(ctx, store.Provider{
			Name:     "primary",
			Endpoint: endpoint,
			Model:    model,
			APIKey:   apiKey,
			Priority: 1,
			IsActive: true,
		})
		if err != nil {
			return fmt.Errorf("insert provider: %w", err)
		}
	}

	// 4. Save settings (Telegram bot token, chat ID, search criteria, rubric, prompts)
	botToken := globalSettings["telegram_bot_token"]
	if botToken == "" {
		botToken = globalSettings["bot_token"]
	}

	settingsToSave := map[string]string{
		"telegram_token":        botToken,
		"telegram_chat_id":      strconv.FormatInt(telegramChatID, 10),
		"target_roles":          targetRoles,
		"target_domains":        targetDomains,
		"min_salary":            strconv.Itoa(minSalary),
		"work_mode":             workMode,
		"scoring_rubric":        scoringRubric,
		"system_prompt":         systemPrompt,
		"schedule":              scheduleTime,
		"normalization_prompt":  globalSettings["normalization_prompt"],
		"classification_prompt": globalSettings["classification_prompt"],
		"hh_queries":            globalSettings["hh_queries"],
	}

	for k, v := range settingsToSave {
		if v != "" {
			slog.Info("importing setting", "key", k)
			if err := st.SetSetting(ctx, k, v); err != nil {
				return fmt.Errorf("save setting %q: %w", k, err)
			}
		}
	}

	return nil
}
