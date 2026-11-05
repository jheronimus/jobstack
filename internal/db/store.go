package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"jobstack/internal/model"

	_ "modernc.org/sqlite"
)

// Store manages persistence in SQLite.
type Store struct {
	db *sql.DB
}

// Open opens an SQLite database at the given path.
// It sets busy_timeout and WAL mode pragmas. For in-memory databases (":memory:"),
// it initializes schema automatically. For persistent databases, InitSchema should
// be called explicitly by the daemon lifecycle.
func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite store: %w", err)
	}

	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set pragmas: %w", err)
	}

	if dsn == ":memory:" {
		if err := initSchema(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("initialize store schema: %w", err)
		}
	}

	return &Store{db: db}, nil
}

// OpenInMemory opens an in-memory database for testing.
func OpenInMemory(ctx context.Context) (*Store, error) {
	return Open(ctx, ":memory:")
}

// OpenReadOnly opens an existing SQLite database in read-only mode.
// Read-only connections never acquire write locks or run DDL migrations,
// allowing concurrent execution with the background daemon.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	dsn := path
	if !strings.HasPrefix(dsn, "file:") {
		dsn = fmt.Sprintf("file:%s?mode=ro", path)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open read-only sqlite store: %w", err)
	}

	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping read-only sqlite store: %w", err)
	}

	_, _ = db.ExecContext(ctx, "PRAGMA busy_timeout = 5000; PRAGMA query_only = ON;")

	return &Store{db: db}, nil
}

// InitSchema initializes schema tables, indexes, and default settings.
// Should be invoked once during daemon startup.
func (s *Store) InitSchema(ctx context.Context) error {
	return initSchema(ctx, s.db)
}

// DB returns the underlying sql.DB instance for raw queries or migrations.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// --- Settings ---

// SetSetting writes or updates a setting in the settings table.
func (s *Store) SetSetting(ctx context.Context, key, val string) error {
	const query = `
	INSERT INTO settings (key, value, updated_at)
	VALUES (?, ?, ?)
	ON CONFLICT(key) DO UPDATE SET
		value = excluded.value,
		updated_at = excluded.updated_at;
	`
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, query, key, val, now); err != nil {
		return fmt.Errorf("set setting %q: %w", key, err)
	}
	return nil
}

// GetSetting retrieves a setting value by key.
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?;", key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting %q: %w", key, err)
	}
	return val, nil
}

// GetAllSettings returns all key-value pairs from the settings table.
func (s *Store) GetAllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings;")
	if err != nil {
		return nil, fmt.Errorf("query settings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		result[k] = v
	}
	return result, rows.Err()
}

// ParseDBTime parses timestamps stored in SQLite, accommodating RFC3339, standard SQLite
// "2006-01-02 15:04:05", and other common variations.
func ParseDBTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	formats := []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unable to parse db time %q", s)
}

// --- Schedule ---

// GetScheduleTask retrieves the schedule record for the given task name.
func (s *Store) GetScheduleTask(ctx context.Context, taskName string) (*model.ScheduleItem, error) {
	const query = `
	SELECT task_name, period, interval_hours, first_run_time, last_run_at, COALESCE(last_status, ''), COALESCE(last_result, ''), COALESCE(last_count, 0), is_enabled
	FROM schedule
	WHERE task_name = ?
	LIMIT 1;
	`
	var (
		item       model.ScheduleItem
		lastRunStr sql.NullString
		isEnabled  int
	)

	err := s.db.QueryRowContext(ctx, query, taskName).Scan(
		&item.TaskName,
		&item.Period,
		&item.IntervalHours,
		&item.FirstRunTime,
		&lastRunStr,
		&item.LastStatus,
		&item.LastResult,
		&item.LastCount,
		&isEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query schedule task %q: %w", taskName, err)
	}

	item.IsEnabled = isEnabled == 1
	if lastRunStr.Valid && lastRunStr.String != "" {
		if t, err := ParseDBTime(lastRunStr.String); err == nil {
			item.LastRunAt = &t
		}
	}

	return &item, nil
}

// GetAllScheduleTasks retrieves all schedule records mapped by task_name.
func (s *Store) GetAllScheduleTasks(ctx context.Context) (map[string]model.ScheduleItem, error) {
	const query = `
	SELECT task_name, period, interval_hours, first_run_time, last_run_at, COALESCE(last_status, ''), COALESCE(last_result, ''), COALESCE(last_count, 0), is_enabled
	FROM schedule;
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query all schedule tasks: %w", err)
	}
	defer rows.Close()

	items := make(map[string]model.ScheduleItem)
	for rows.Next() {
		var (
			item       model.ScheduleItem
			lastRunStr sql.NullString
			isEnabled  int
		)
		if err := rows.Scan(
			&item.TaskName,
			&item.Period,
			&item.IntervalHours,
			&item.FirstRunTime,
			&lastRunStr,
			&item.LastStatus,
			&item.LastResult,
			&item.LastCount,
			&isEnabled,
		); err != nil {
			return nil, fmt.Errorf("scan schedule task: %w", err)
		}
		item.IsEnabled = isEnabled == 1
		if lastRunStr.Valid && lastRunStr.String != "" {
			if t, err := ParseDBTime(lastRunStr.String); err == nil {
				item.LastRunAt = &t
			}
		}
		items[item.TaskName] = item
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schedule tasks: %w", err)
	}
	return items, nil
}

// RecordTaskRun persists the execution outcome, timestamp, and processed item count for a task.
func (s *Store) RecordTaskRun(ctx context.Context, taskName string, runAt time.Time, status string, result string, count int) error {
	timeStr := runAt.UTC().Format(time.RFC3339)
	const query = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, last_run_at, last_status, last_result, last_count, is_enabled)
	VALUES (?, 'interval', 1, '00:00', ?, ?, ?, ?, 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at,
		last_status = excluded.last_status,
		last_result = excluded.last_result,
		last_count = excluded.last_count;
	`
	_, err := s.db.ExecContext(ctx, query, taskName, timeStr, status, result, count)
	if err != nil {
		return fmt.Errorf("record task run %q: %w", taskName, err)
	}
	return nil
}

// UpdateScheduleLastRun updates the last_run_at timestamp for a scheduled task.
func (s *Store) UpdateScheduleLastRun(ctx context.Context, taskName string, lastRun time.Time) error {
	timeStr := lastRun.UTC().Format(time.RFC3339)
	const query = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, last_run_at, is_enabled)
	VALUES (?, 'daily', 24, '11:00', ?, 1)
	ON CONFLICT(task_name) DO UPDATE SET
		last_run_at = excluded.last_run_at;
	`
	_, err := s.db.ExecContext(ctx, query, taskName, timeStr)
	if err != nil {
		return fmt.Errorf("update schedule last run %q: %w", taskName, err)
	}
	return nil
}

// --- Schema & Migrations ---

const schemaDDL = `
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS ads (
    id TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    source TEXT NOT NULL,
    hh_id TEXT,
    tg_id TEXT,
    category TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL,
    published_at TEXT NOT NULL,
    processed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_ads_fingerprint ON ads(fingerprint);
CREATE INDEX IF NOT EXISTS idx_ads_hh_id ON ads(hh_id) WHERE hh_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ads_tg_id ON ads(tg_id) WHERE tg_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ads_unprocessed ON ads(processed_at) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_ads_published_at ON ads(published_at);

CREATE TABLE IF NOT EXISTS jobs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    employer TEXT NOT NULL,
    location TEXT,
    work_mode TEXT,
    salary TEXT,
    body TEXT NOT NULL,
    score INTEGER,
    fit_reason TEXT,
    ranked_at TEXT,
    extra_urls TEXT DEFAULT ''
);

CREATE TABLE IF NOT EXISTS digests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at TEXT NOT NULL,
    digest_text TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'delivered'
);

CREATE INDEX IF NOT EXISTS idx_digests_created_at ON digests(created_at);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule (
    task_name TEXT PRIMARY KEY,
    period TEXT NOT NULL,
    interval_hours INTEGER NOT NULL DEFAULT 1,
    first_run_time TEXT NOT NULL,
    last_run_at TEXT,
    last_status TEXT,
    last_result TEXT,
    last_count INTEGER DEFAULT 0,
    is_enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS leaderboard (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    verdict INTEGER NOT NULL,
    reviewed_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bugs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    note TEXT NOT NULL,
    filed_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS channel_state (
    channel_id INTEGER PRIMARY KEY,
    username TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    last_message_id INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT ''
);
`

func initSchema(ctx context.Context, db *sql.DB) error {
	// Pre-migration alter table steps for existing installs
	_, _ = db.ExecContext(ctx, "ALTER TABLE ads ADD COLUMN hh_id TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE ads ADD COLUMN tg_id TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN extra_urls TEXT DEFAULT '';")
	_, _ = db.ExecContext(ctx, "ALTER TABLE schedule ADD COLUMN last_result TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE schedule ADD COLUMN last_count INTEGER DEFAULT 0;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE channel_state ADD COLUMN username TEXT NOT NULL DEFAULT '';")
	_, _ = db.ExecContext(ctx, "ALTER TABLE channel_state ADD COLUMN title TEXT NOT NULL DEFAULT '';")

	// Backfill hh_id and tg_id for existing legacy ad records
	_, _ = db.ExecContext(ctx, "UPDATE ads SET tg_id = SUBSTR(id, 4) WHERE id LIKE 'tg:%' AND (tg_id IS NULL OR tg_id = '');")
	_, _ = db.ExecContext(ctx, "UPDATE ads SET hh_id = SUBSTR(id, 4) WHERE id LIKE 'hh:%' AND (hh_id IS NULL OR hh_id = '');")
	_, _ = db.ExecContext(ctx, `
UPDATE ads
SET tg_id = (SELECT username FROM channel_state WHERE channel_state.channel_id = CAST(SUBSTR(ads.tg_id, 1, INSTR(ads.tg_id, ':') - 1) AS INTEGER)) || ':' || SUBSTR(ads.tg_id, INSTR(ads.tg_id, ':') + 1)
WHERE ads.source = 'telegram'
  AND ads.tg_id LIKE '%:%'
  AND EXISTS (
      SELECT 1 FROM channel_state
      WHERE channel_state.channel_id = CAST(SUBSTR(ads.tg_id, 1, INSTR(ads.tg_id, ':') - 1) AS INTEGER)
        AND channel_state.username != ''
  );
`)

	if _, err := db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	_, _ = db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_jobs_unranked ON jobs(ranked_at) WHERE ranked_at IS NULL;")
	_, _ = db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_jobs_score ON jobs(score DESC) WHERE score IS NOT NULL;")

	const defaultSettings = `
	INSERT INTO settings (key, value, updated_at) VALUES
		('schedule', '11:00', datetime('now')),
		('telegram_token', '', datetime('now')),
		('telegram_chat_id', '', datetime('now')),
		('hh_queries', '', datetime('now')),
		('ai_look_for', 'Product Management, Marketing, Content, Growth, Tech/Digital roles', datetime('now')),
		('ai_avoid', 'Software Engineering, DevOps, MLM, crypto scams, cold outreach sales', datetime('now')),
		('ai_min_score', '70', datetime('now')),
		('ai_system_prompt', 'Ты строгий оценщик вакансий для кандидата.
Оценивай каждую вакансию от 0 до 100 по соответствию целевым критериям.
Ставь высокий балл (>=75) ТОЛЬКО если роль точно соответствует целевым критериям.
Ставь низкий балл (<40), если роль подпадает под критерии исключения или является нерелевантной разработкой.
Поле fit_reason пиши строго на русском языке кратко (1-2 предложения), объясняя почему вакансия подходит или отклонена.', datetime('now')),
		('endpoint', 'http://127.0.0.1:8080', datetime('now')),
		('system1_model', 'laya', datetime('now')),
		('system2_model', 'qwen', datetime('now'))
	ON CONFLICT(key) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSettings); err != nil {
		return fmt.Errorf("init default settings: %w", err)
	}

	// Migrate legacy llmd_endpoint if present
	_, _ = db.ExecContext(ctx, `
		UPDATE settings
		SET value = (SELECT value FROM settings WHERE key = 'llmd_endpoint')
		WHERE key = 'endpoint'
		  AND EXISTS (SELECT 1 FROM settings WHERE key = 'llmd_endpoint' AND value != '');
	`)

	const defaultSchedule = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, is_enabled) VALUES
		('tg', 'every_n_hours', 1, '00:00', 1),
		('hh', 'every_n_hours', 1, '00:00', 1),
		('digest', 'daily', 24, '09:00', 1),
		('hh_raise', 'every_n_hours', 4, '00:00', 1)
	ON CONFLICT(task_name) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSchedule); err != nil {
		return fmt.Errorf("init default schedule: %w", err)
	}

	_, _ = db.ExecContext(ctx, `
		UPDATE schedule
		SET interval_hours = 1
		WHERE task_name IN ('tg', 'hh') AND interval_hours = 2;
	`)

	return nil
}
