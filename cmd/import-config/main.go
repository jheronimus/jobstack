package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"jobstack/internal/db"
	"jobstack/internal/fetch/telegram"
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
	st, err := db.Open(ctx, *goDBPath)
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

func importSettings(ctx context.Context, pyDB *sql.DB, st *db.Store) error {
	var (
		endpoint       string
		apiKey         string
		model          string
		botToken       string
		telegramChatID int64
		targetRoles    string
		targetDomains  string
		minSalary      int
		workMode       string
		scoringRubric  string
		systemPrompt   string
		scheduleTime   string
		filterPrompt   string
		classifyPrompt string
		hhQueries      string
		customPrompt   string
	)

	// 1. Try reading global_settings table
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
		filterPrompt = kvSettings["filter_prompt"]
		if filterPrompt == "" {
			filterPrompt = kvSettings["normalization_prompt"]
		}
		classifyPrompt = kvSettings["rank_prompt"]
		if classifyPrompt == "" {
			classifyPrompt = kvSettings["classification_prompt"]
		}
		hhQueries = kvSettings["hh_queries"]
		scheduleTime = kvSettings["schedule"]
		botToken = kvSettings["telegram_bot_token"]
		if botToken == "" {
			botToken = kvSettings["bot_token"]
		}
	}

	// 2. Read primary user prefs & telegram_id
	userRow := pyDB.QueryRowContext(ctx, `SELECT telegram_id FROM users WHERE is_me = 1 LIMIT 1;`)
	if err := userRow.Scan(&telegramChatID); err != nil {
		_ = pyDB.QueryRowContext(ctx, `SELECT telegram_id FROM users LIMIT 1;`).Scan(&telegramChatID)
	}

	if telegramChatID != 0 {
		_ = pyDB.QueryRowContext(ctx, `
			SELECT COALESCE(custom_prompt, '') FROM user_prefs WHERE telegram_id = ? LIMIT 1;
		`, telegramChatID).Scan(&customPrompt)
	}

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

	// 3. Save Providers (check ai_profiles table first)
	profRows, err := pyDB.QueryContext(ctx, `SELECT name, endpoint, api_key, model, is_active FROM ai_profiles ORDER BY is_active DESC, id ASC;`)
	if err == nil {
		defer func() { _ = profRows.Close() }()
		priority := 1
		for profRows.Next() {
			var pName, pEndpoint, pKey, pModel string
			var pActive int
			if err := profRows.Scan(&pName, &pEndpoint, &pKey, &pModel, &pActive); err == nil {
				slog.Info("importing AI profile", "name", pName, "model", pModel, "active", pActive, "priority", priority)
				_ = st.SaveProvider(ctx, db.Provider{
					Name:     pName,
					Endpoint: pEndpoint,
					Model:    pModel,
					APIKey:   pKey,
					Priority: priority,
					IsActive: true,
				})
				priority++
			}
		}
	} else if apiKey != "" {
		if endpoint == "" {
			endpoint = "https://api.openai.com/v1"
		}
		if model == "" {
			model = "gpt-4o-mini"
		}
		slog.Info("importing primary AI provider", "model", model, "endpoint", endpoint)
		_ = st.SaveProvider(ctx, db.Provider{
			Name:     "primary",
			Endpoint: endpoint,
			Model:    model,
			APIKey:   apiKey,
			Priority: 1,
			IsActive: true,
		})
	}

	// 4. Save Key-Value Settings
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
		"filter_prompt":         filterPrompt,
		"normalization_prompt":  filterPrompt,
		"rank_prompt":           classifyPrompt,
		"classification_prompt": classifyPrompt,
		"hh_queries":            hhQueries,
	}

	for k, v := range settingsToSave {
		if v != "" {
			slog.Info("importing setting", "key", k)
			if err := st.SetSetting(ctx, k, v); err != nil {
				return fmt.Errorf("save setting %q: %w", k, err)
			}
		}
	}

	// 5. Read channels if present
	var channelTargets []telegram.ChannelTarget
	chRows, err := pyDB.QueryContext(ctx, "SELECT channel_id, COALESCE(username, ''), COALESCE(folder, 'default') FROM telegram_channels;")
	if err != nil {
		chRows, err = pyDB.QueryContext(ctx, "SELECT channel_id, COALESCE(name, ''), COALESCE(folder, 'default') FROM channels;")
	}
	if err == nil {
		defer func() { _ = chRows.Close() }()
		for chRows.Next() {
			var id int64
			var username, folder string
			if err := chRows.Scan(&id, &username, &folder); err == nil {
				channelTargets = append(channelTargets, telegram.ChannelTarget{
					ID:       id,
					Username: username,
					Category: folder,
				})
			}
		}
		if len(channelTargets) > 0 {
			chBytes, _ := json.Marshal(channelTargets)
			_ = st.SetSetting(ctx, "telegram_channels", string(chBytes))
			slog.Info("imported telegram channels", "count", len(channelTargets))
		}
	}

	return nil
}
