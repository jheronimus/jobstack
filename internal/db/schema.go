package db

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
    last_message_id INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT ''
);
`

func initSchema(ctx context.Context, db *sql.DB) error {
	// Idempotent column migrations for existing databases before running schemaDDL indexes
	_, _ = db.ExecContext(ctx, "ALTER TABLE ads ADD COLUMN hh_id TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE ads ADD COLUMN tg_id TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN score INTEGER;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN fit_reason TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN ranked_at TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE jobs ADD COLUMN extra_urls TEXT DEFAULT '';")
	_, _ = db.ExecContext(ctx, "ALTER TABLE schedule ADD COLUMN last_status TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE schedule ADD COLUMN last_result TEXT;")
	_, _ = db.ExecContext(ctx, "ALTER TABLE schedule ADD COLUMN last_count INTEGER DEFAULT 0;")

	// Backfill hh_id and tg_id for existing legacy ad records
	_, _ = db.ExecContext(ctx, "UPDATE ads SET tg_id = SUBSTR(id, 4) WHERE id LIKE 'tg:%' AND (tg_id IS NULL OR tg_id = '');")
	_, _ = db.ExecContext(ctx, "UPDATE ads SET hh_id = SUBSTR(id, 4) WHERE id LIKE 'hh:%' AND (hh_id IS NULL OR hh_id = '');")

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

	// Update tg and hh to 1 hour if set to 2 hours
	_, _ = db.ExecContext(ctx, `
		UPDATE schedule
		SET interval_hours = 1
		WHERE task_name IN ('tg', 'hh') AND interval_hours = 2;
	`)

	return nil
}
