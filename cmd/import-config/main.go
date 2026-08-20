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
	// 1. Read global_settings from Python DB (supports both column-based and key-value formats)
	var (
		endpoint             string
		apiKey               string
		model                string
		filterPrompt         string
		classifyPrompt       string
		hhQueries            string
		scheduleTime         string
		botToken             string
		telegramChatID       int64
		customPrompt         string
		targetRoles          string
		targetDomains        string
		minSalary            int
		workMode             string
		scoringRubric        string
		systemPrompt         string
	)

	// Try reading column-based global_settings (Python SQLite schema)
	colRow := pyDB.QueryRowContext(ctx, `
		SELECT COALESCE(openai_endpoint, ''), COALESCE(openai_api_key, ''), COALESCE(openai_model, ''),
		       COALESCE(filter_prompt, ''), COALESCE(classify_prompt, ''),
		       COALESCE(hh_search_queries_json, ''), COALESCE(pipeline_run_at, '09:00')
		FROM global_settings
		LIMIT 1;
	`)
	if err := colRow.Scan(&endpoint, &apiKey, &model, &filterPrompt, &classifyPrompt, &hhQueries, &scheduleTime); err != nil {
		// Fallback to key-value table if column-based scan fails
		slog.Debug("column-based global_settings not found, trying key-value format", "err", err)
		kvSettings := make(map[string]string)
		rows, err := pyDB.QueryContext(ctx, "SELECT key, value FROM global_settings;")
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var k, v string
				if err := rows.Scan(&k, &v); err == nil {
					kvSettings[k] = v
				}
			}
			endpoint = kvSettings["llm_base_url"]
			if endpoint == "" {
				endpoint = kvSettings["llm_endpoint"]
			}
			apiKey = kvSettings["llm_api_key"]
			model = kvSettings["llm_model"]
			filterPrompt = kvSettings["normalization_prompt"]
			classifyPrompt = kvSettings["classification_prompt"]
			hhQueries = kvSettings["hh_queries"]
			scheduleTime = kvSettings["schedule"]
			botToken = kvSettings["telegram_bot_token"]
			if botToken == "" {
				botToken = kvSettings["bot_token"]
			}
		}
	}

	// 2. Read primary user prefs & telegram_id
	// First try user_prefs with target_roles or custom_prompt
	userRow := pyDB.QueryRowContext(ctx, `
		SELECT telegram_id FROM users WHERE is_me = 1 LIMIT 1;
	`)
	if err := userRow.Scan(&telegramChatID); err != nil {
		// Fallback: first user
		_ = pyDB.QueryRowContext(ctx, `SELECT telegram_id FROM users LIMIT 1;`).Scan(&telegramChatID)
	}

	// Try reading custom_prompt from user_prefs
	if telegramChatID != 0 {
		_ = pyDB.QueryRowContext(ctx, `
			SELECT COALESCE(custom_prompt, '') FROM user_prefs WHERE telegram_id = ? LIMIT 1;
		`, telegramChatID).Scan(&customPrompt)
	}

	// Also try structured user_prefs if present
	_ = pyDB.QueryRowContext(ctx, `
		SELECT COALESCE(target_roles, ''), COALESCE(target_domains, ''),
		       COALESCE(min_salary, 0), COALESCE(work_mode, 'any'),
		       COALESCE(prompt_rubric, ''), COALESCE(prompt_system, '')
		FROM user_prefs WHERE telegram_id = ? LIMIT 1;
	`, telegramChatID).Scan(
		&targetRoles,
		&targetDomains,
		&minSalary,
		&workMode,
		&scoringRubric,
		&systemPrompt,
	)

	if scoringRubric == "" && customPrompt != "" {
		scoringRubric = customPrompt
	}

	// Fallback to env vars if not set
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if telegramChatID == 0 {
		if recip := os.Getenv("TELEGRAM_RECIPIENT"); recip != "" {
			telegramChatID, _ = strconv.ParseInt(recip, 10, 64)
		}
	}

	// 3. Populate AI Provider in Go DB
	if endpoint == "" {
		endpoint = "https://api.openai.com/v1"
	}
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
		"normalization_prompt":  filterPrompt,
		"classification_prompt": classifyPrompt,
		"hh_queries":            hhQueries,
	}

	for k, v := range settingsToSave {
		if v != "" && v != "0" {
			slog.Info("importing setting", "key", k)
			if err := st.SetSetting(ctx, k, v); err != nil {
				return fmt.Errorf("save setting %q: %w", k, err)
			}
		}
	}

	return nil
}
