CREATE TABLE IF NOT EXISTS hh_refresh_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    started_at TEXT NOT NULL,
    completed_at TEXT,
    status TEXT NOT NULL,
    pages_visited INTEGER DEFAULT 0,
    error_message TEXT
);
