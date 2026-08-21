package store

import (
	"context"
	"database/sql"
	"fmt"
)

const schemaDDL = `
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS ads (
    id TEXT PRIMARY KEY,
    fingerprint TEXT NOT NULL,
    source TEXT NOT NULL,
    category TEXT NOT NULL DEFAULT '',
    payload TEXT NOT NULL,
    published_at TEXT NOT NULL,
    processed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_ads_fingerprint ON ads(fingerprint);
CREATE INDEX IF NOT EXISTS idx_ads_unprocessed ON ads(processed_at) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_ads_published_at ON ads(published_at);

CREATE TABLE IF NOT EXISTS jobs (
    ads_id TEXT PRIMARY KEY REFERENCES ads(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    employer TEXT NOT NULL,
    location TEXT,
    work_mode TEXT,
    salary TEXT,
    body TEXT NOT NULL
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

CREATE TABLE IF NOT EXISTS providers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    model TEXT NOT NULL,
    api_key TEXT NOT NULL,
    priority INTEGER NOT NULL DEFAULT 1,
    is_active INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_providers_priority ON providers(priority ASC) WHERE is_active = 1;

CREATE TABLE IF NOT EXISTS schedule (
    task_name TEXT PRIMARY KEY,
    period TEXT NOT NULL,
    interval_hours INTEGER NOT NULL DEFAULT 1,
    first_run_time TEXT NOT NULL,
    last_run_at TEXT,
    is_enabled INTEGER NOT NULL DEFAULT 1
);
`

func initSchema(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	const defaultSettings = `
	INSERT INTO settings (key, value, updated_at) VALUES
		('target_roles', '', datetime('now')),
		('target_domains', '', datetime('now')),
		('min_salary', '0', datetime('now')),
		('work_mode', 'any', datetime('now')),
		('system_prompt', '', datetime('now')),
		('scoring_rubric', '', datetime('now')),
		('schedule', '09:00', datetime('now')),
		('telegram_token', '', datetime('now')),
		('telegram_chat_id', '', datetime('now')),
		('hh_queries', '', datetime('now'))
	ON CONFLICT(key) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSettings); err != nil {
		return fmt.Errorf("init default settings: %w", err)
	}

	const defaultSchedule = `
	INSERT INTO schedule (task_name, period, interval_hours, first_run_time, is_enabled) VALUES
		('fetch', 'every_n_hours', 1, '00:00', 1),
		('digest', 'daily', 24, '09:00', 1)
	ON CONFLICT(task_name) DO NOTHING;
	`
	if _, err := db.ExecContext(ctx, defaultSchedule); err != nil {
		return fmt.Errorf("init default schedule: %w", err)
	}

	return nil
}
