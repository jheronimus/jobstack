package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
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

	// Migrate legacy setting keys and drop obsolete prompts
	const migrateSettings = `
	UPDATE settings SET key = 'filter_prompt' WHERE key = 'normalization_prompt' AND NOT EXISTS (SELECT 1 FROM settings s2 WHERE s2.key = 'filter_prompt');
	UPDATE settings SET key = 'rank_prompt' WHERE key = 'classification_prompt' AND NOT EXISTS (SELECT 1 FROM settings s2 WHERE s2.key = 'rank_prompt');
	DELETE FROM settings WHERE key IN ('normalization_prompt', 'classification_prompt', 'digest_template', 'digest_prompt');
	`
	_, _ = db.ExecContext(ctx, migrateSettings)

	// Strip legacy embedded JSON schemas from stored filter_prompt and rank_prompt
	type promptKV struct{ k, v string }
	var toClean []promptKV
	if promptRows, err := db.QueryContext(ctx, "SELECT key, value FROM settings WHERE key IN ('filter_prompt', 'rank_prompt');"); err == nil {
		for promptRows.Next() {
			var item promptKV
			if err := promptRows.Scan(&item.k, &item.v); err == nil {
				toClean = append(toClean, item)
			}
		}
		_ = promptRows.Close()
	}
	for _, item := range toClean {
		if idx := strings.Index(item.v, "Верни только JSON"); idx > 0 {
			cleaned := strings.TrimSpace(item.v[:idx])
			_, _ = db.ExecContext(ctx, "UPDATE settings SET value = ?, updated_at = datetime('now') WHERE key = ?;", cleaned, item.k)
		}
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
